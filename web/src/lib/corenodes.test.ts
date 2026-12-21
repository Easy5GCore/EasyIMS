import test from "node:test";
import assert from "node:assert/strict";
import { coreNodeMap, coreNodeText, missingCorePeers } from "./corenodes.ts";

test("coreNodeText names the node and its role", () => {
  assert.equal(coreNodeText("a", "active"), "core node a, active");
  assert.equal(coreNodeText("b", ""), "core node b");
  assert.equal(coreNodeText("", "single"), "");
  assert.equal(coreNodeText(undefined, undefined), "");
});

test("coreNodeMap keeps only the neighbors that are core nodes", () => {
  const m = coreNodeMap([
    { address: "192.0.2.10", core_node: "a", core_role: "active" },
    { address: "192.0.2.99" },
  ]);
  assert.deepEqual([...m.keys()], ["192.0.2.10"]);
  assert.equal(m.get("192.0.2.10")?.role, "active");
});

test("missingCorePeers lists core speakers without a neighbor", () => {
  const miss = missingCorePeers(
    [
      { address: "192.0.2.10", node: "a" },
      { address: "192.0.2.11", node: "b" },
    ],
    [{ address: "192.0.2.10" }],
  );
  assert.deepEqual(miss.map((p) => p.node), ["b"]);
});
