// Run: npm --prefix web test
import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { componentDocs, upstreamLinks } from "./componentDocs.ts";
import { componentSubgroups } from "./componentNav.ts";

test("every component in the nav has documentation, and every page exists", () => {
  for (const g of componentSubgroups)
    for (const c of g.members) assert.ok(componentDocs[c]?.length, `${c} has no docs`);
  for (const [c, pages] of Object.entries(componentDocs))
    for (const p of pages) assert.ok(existsSync(new URL(`../docs/${p}.md`, import.meta.url)), `${c}: missing docs/${p}.md`);
});

test("the Components guide and Configuration and deploy list the component route", () => {
  for (const p of ["ims/components", "operations/configuration-and-deploy"]) {
    const raw = readFileSync(new URL(`../docs/${p}.md`, import.meta.url), "utf8");
    assert.match(raw, /^routes:.*\/config\/\$component/m, p);
  }
});

test("upstream links come from http sources only", () => {
  const l = upstreamLinks(["https://github.com/a/b/archive/refs/tags/1.0.tar.gz (src)", "mariadbd --help", "https://raw.githubusercontent.com/x/y/main/redis.conf"]);
  assert.equal(l.length, 2);
  assert.equal(l[0].url, "https://github.com/a/b/archive/refs/tags/1.0.tar.gz");
  assert.match(l[1].label, /redis\.conf/);
});
