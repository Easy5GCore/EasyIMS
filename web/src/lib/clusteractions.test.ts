// Run: npm --prefix web test. EasyIMS's Make Active wiring: every pair
// switches from this node, through its own POST /ha/cluster/switchover.
import { test } from "node:test";
import assert from "node:assert/strict";
import { CLUSTER_KINDS, SWITCH_NO, type ClusterHAStatusLike } from "./cluster.ts";
import { imsSwitchCall, imsSwitchCaps, OWN_PAIR } from "./clusteractions.ts";

const active = (eligible = true): ClusterHAStatusLike => ({ role: "active", node: "a", peer: { role: "standby", node: "b", health: { ok: true }, attached: true, eligible } });

test("EasyIMS's page switches every pair; ha.write for all; its own HA status rules the IMS pair only", () => {
  assert.equal(OWN_PAIR, "ims");
  const c = imsSwitchCaps(active(), true);
  for (const k of CLUSTER_KINDS) assert.deepEqual(c[k], { denied: null, block: null }, k);
  const ne = imsSwitchCaps(active(false), true);
  assert.equal(ne.ims.block?.word, "Standby Not Eligible");
  for (const k of ["core", "epdg", "dns"] as const) assert.equal(ne[k].block, null, k);
  // On the standby's page (or a single node) nothing local stands against it: the backend decides.
  assert.deepEqual(imsSwitchCaps({ ...active(), role: "standby" }, true).ims, { denied: null, block: null });
  assert.deepEqual(imsSwitchCaps(null, true).ims, { denied: null, block: null });
  for (const k of CLUSTER_KINDS) assert.deepEqual(imsSwitchCaps(null, false)[k].denied, SWITCH_NO.admin, k);
});

test("each pair's Make Active calls this node's POST /ha/cluster/switchover with the pair and the node", async () => {
  const sent: unknown[] = [];
  const call = imsSwitchCall(async (path, body) => (sent.push([path, body]), { accepted: body.pair !== "core", reason: body.pair === "core" ? "peer not caught up" : "" }));
  assert.deepEqual(await call("ims", "b"), { accepted: true, reason: "" });
  assert.deepEqual(await call("core", "a"), { accepted: false, reason: "peer not caught up" });
  await call("epdg", "a");
  await call("epdg", "b");
  assert.deepEqual(sent, [
    ["/ha/cluster/switchover", { pair: "ims", node: "b" }],
    ["/ha/cluster/switchover", { pair: "core", node: "a" }],
    ["/ha/cluster/switchover", { pair: "epdg", node: "a" }],
    ["/ha/cluster/switchover", { pair: "epdg", node: "b" }],
  ]);
});
