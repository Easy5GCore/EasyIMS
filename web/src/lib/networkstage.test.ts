import { test } from "node:test";
import assert from "node:assert/strict";
import { stageNetworkModel, takeStagedNetwork } from "./networkstage.ts";

function memory() {
  const m = new Map<string, string>();
  return {
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
  };
}

test("a staged model is taken once", () => {
  const s = memory();
  stageNetworkModel({ interfaces: [{ name: "ims0" }] }, s);
  assert.deepEqual(takeStagedNetwork(s), { interfaces: [{ name: "ims0" }] });
  assert.equal(takeStagedNetwork(s), null);
});

test("nothing staged, or unreadable, gives null", () => {
  const s = memory();
  assert.equal(takeStagedNetwork(s), null);
  s.setItem("easyims.network.staged", "{nope");
  assert.equal(takeStagedNetwork(s), null);
  assert.equal(takeStagedNetwork(undefined), null);
});
