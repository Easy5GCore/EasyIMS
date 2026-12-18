import { test } from "node:test";
import assert from "node:assert/strict";
import { poolSummary, todoText } from "./poolroutes.ts";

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
  assert.deepEqual(out.todo, { add: 1, update: 1, remove: 1 });
  assert.equal(todoText(out.todo), "Update routes (1 to add, 1 to change, 1 to remove)");
  assert.equal(todoText({ add: 0, update: 0, remove: 0 }), "Update routes");
});
