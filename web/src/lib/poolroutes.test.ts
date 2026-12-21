import { test } from "node:test";
import assert from "node:assert/strict";
import { poolSummary, todoText, resolvedPools } from "./poolroutes.ts";

test("poolSummary: BGP, in step and out of step", () => {
  assert.equal(poolSummary({ needed: false, changes: [] }).label, "Learned over BGP");
  const ok = poolSummary({ needed: true, changes: [{ pool: "a", action: "ok" }] });
  assert.equal(ok.tone, "ok");
  const out = poolSummary({
    needed: true,
    changes: [
      { pool: "a", action: "add" },
      { pool: "b", action: "remove" },
      { pool: "c", action: "update" },
      { pool: "d", action: "ok" },
    ],
  });
  assert.equal(out.tone, "warn");
  assert.deepEqual(out.todo, { add: 1, update: 1, remove: 1, peers: 0 });
  assert.equal(todoText(out.todo), "Update routes (1 to add, 1 to change, 1 to remove)");
  assert.equal(todoText({ add: 0, update: 0, remove: 0, peers: 0 }), "Update routes");
});

test("poolSummary: BGP core with neighbors to add and fallbacks to change", () => {
  const s = poolSummary({
    needed: false,
    changes: [
      { pool: "a", action: "update" },
      { pool: "b", action: "update" },
      { pool: "c", action: "add" },
    ],
    peers: [{ action: "ok" }, { action: "add" }],
  });
  assert.equal(s.tone, "warn");
  assert.deepEqual(s.todo, { add: 1, update: 2, remove: 0, peers: 1 });
  assert.equal(todoText(s.todo), "Update (1 neighbor to add, 1 route to add, 2 to change)");
  assert.equal(todoText({ add: 0, update: 3, remove: 0, peers: 2 }), "Update (2 neighbors to add, 3 to change)");
});

test("poolSummary: BGP core already in step, or with a neighbor to add by hand", () => {
  const ok = poolSummary({ needed: false, changes: [{ pool: "a", action: "ok" }], peers: [{ action: "ok" }, { action: "ok" }] });
  assert.equal(ok.tone, "ok");
  assert.equal(ok.label, "In step with the core");
  const hand = poolSummary({ needed: false, changes: [], peers: [{ action: "manual" }] });
  assert.equal(hand.tone, "warn");
  assert.equal(poolSummary({ needed: false, changes: [], peers: [] }).label, "Learned over BGP");
});

test("resolvedPools: pools whose route resolves through routing", () => {
  const set = resolvedPools([
    { destination: "198.51.100.0/24", recursive: true },
    { destination: "203.0.113.0/24" },
  ]);
  assert.ok(set.has("198.51.100.0/24"));
  assert.ok(!set.has("203.0.113.0/24"));
  assert.equal(resolvedPools(undefined).size, 0);
});
