import { test } from "node:test";
import assert from "node:assert/strict";
import { countsLine, diffNotices, itemPathId, statusCounts, statusLabel, statusTone, visibleItems, type MockItem, type MockItemDiff } from "./mockrestore.ts";

const item = (id: string, status: string): MockItem => ({ id, group: "files", kind: "file", name: id, status: status as MockItem["status"], diffable: true, summary: "" });
const items = [item("a", "changed"), item("b", "unchanged"), item("c", "added"), item("d", "kept"), item("e", "removed"), item("f", "unchanged")];

test("only changed, added and removed items show by default", () => {
  assert.deepEqual(visibleItems(items, false).map((i) => i.id), ["a", "c", "e"]);
  assert.equal(visibleItems(items, true).length, 6);
});

test("status chips use the diff colours", () => {
  assert.equal(statusTone("added"), "ok");
  assert.equal(statusTone("removed"), "err");
  assert.equal(statusTone("changed"), "warn");
  assert.equal(statusTone("kept"), "info");
  assert.equal(statusTone("unchanged"), "neutral");
  assert.equal(statusLabel("added"), "Added");
});

test("counts line", () => {
  assert.equal(statusCounts(items).unchanged, 2);
  assert.equal(countsLine(items), "1 changed, 1 added, 1 removed, 1 kept, 2 unchanged");
  assert.equal(countsLine([]), "nothing to compare");
});

test("notices say when text is masked or cut", () => {
  const d: MockItemDiff = { id: "x", name: "x", language: "text", current: "", backup: "", masked: true, truncated: true, note: "Binary file." };
  const n = diffNotices(d);
  assert.equal(n.length, 3);
  assert.match(n[0], /masked/);
  assert.match(n[1], /1 MiB/);
  assert.equal(diffNotices({ ...d, masked: false, truncated: false, note: "" }).length, 0);
});

test("item ids are escaped as one path segment", () => {
  assert.equal(itemPathId("f:/etc/easyims/a b.conf"), "f%3A%2Fetc%2Feasyims%2Fa%20b.conf");
  assert.equal(decodeURIComponent(itemPathId("db:ims_hss_db.auc")), "db:ims_hss_db.auc");
});
