// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  callStates,
  compiledNeedsRebuild,
  compiledSummary,
  fleetViews,
  forwardsOf,
  outcomeLabel,
  outcomeTone,
  ruleChip,
} from "./fleetservices.ts";

const off = { on: false, target: "" };

test("every view and state has a label and an explanation", () => {
  assert.deepEqual(fleetViews.map((v) => v.value), ["cfu", "forwarding", "unsupported"]);
  assert.deepEqual(
    callStates.map((s) => s.value),
    ["idle", "busy", "no-answer", "not-reachable", "unregistered"],
  );
  for (const x of [...fleetViews, ...callStates]) {
    assert.ok(x.label && x.hint, x.value);
    assert.ok(/^[A-Z]/.test(x.label), `Title Case: ${x.label}`);
  }
});

test("forwardsOf lists only the active forwards with a target", () => {
  const r = { cfu: { on: true, target: "tel:+15125550100" }, cfb: off, cfnry: { on: true, target: "sip:vm@x" }, cfnrc: { on: true, target: "" }, cfnl: off };
  assert.deepEqual(forwardsOf(r), ["Always: tel:+15125550100", "No Answer: sip:vm@x"]);
});

test("outcomes read as a line and a tone", () => {
  assert.equal(outcomeLabel({ action: "continue" }), "Rings The Called Party");
  assert.equal(outcomeTone({ action: "continue" }), "ok");
  assert.equal(outcomeLabel({ action: "reject", code: 486, reason: "Busy Here" }), "Refused (486 Busy Here)");
  assert.equal(outcomeTone({ action: "reject" }), "err");
  assert.equal(outcomeLabel({ action: "divert", target: "tel:+1" }), "Forwarded");
  assert.equal(outcomeTone({ action: "divert" }), "info");
  assert.equal(outcomeLabel({ action: "other" }), "other");
});

test("matched rules split into service and rule", () => {
  assert.deepEqual(ruleChip("communication-diversion/rule1"), { service: "communication-diversion", rule: "rule1" });
  assert.deepEqual(ruleChip("dnd"), { service: "dnd", rule: "" });
});

test("the compiled banner shows only when rows are stale or missing", () => {
  assert.equal(compiledNeedsRebuild(undefined), false);
  assert.equal(compiledNeedsRebuild({ documents: 5, current: 5, stale: 0, missing: 0 }), false);
  assert.equal(compiledNeedsRebuild({ documents: 5, current: 3, stale: 1, missing: 1 }), true);
  assert.equal(compiledSummary({ documents: 5, current: 3, stale: 1, missing: 1 }), "Documents: 5, Current: 3, Stale: 1, Missing: 1");
  assert.equal(compiledSummary({ documents: 5, current: 5, stale: 0, missing: 0 }), "Documents: 5, Current: 5");
});
