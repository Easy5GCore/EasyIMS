// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  needsAttention,
  sameCfg,
  setUnitRecovery,
  unitName,
  watchLabel,
  watchTone,
} from "./selfcare.ts";

test("recovery switch per service keeps the list sorted and unique", () => {
  let c = { enabled: true, off: [] as string[] };
  c = setUnitRecovery(c, "pyhss-hss.service", false);
  c = setUnitRecovery(c, "asterisk.service", false);
  c = setUnitRecovery(c, "asterisk.service", false);
  assert.deepEqual(c.off, ["asterisk.service", "pyhss-hss.service"]);
  c = setUnitRecovery(c, "asterisk.service", true);
  assert.deepEqual(c.off, ["pyhss-hss.service"]);
});

test("sameCfg ignores order", () => {
  assert.ok(
    sameCfg({ enabled: true, off: ["a", "b"] }, { enabled: true, off: ["b", "a"] }),
  );
  assert.ok(!sameCfg({ enabled: true, off: [] }, { enabled: false, off: [] }));
  assert.ok(!sameCfg({ enabled: true, off: ["a"] }, { enabled: true, off: [] }));
});

test("states have a word and a tone", () => {
  assert.equal(watchLabel("gave_up"), "gave up");
  assert.equal(watchTone("gave_up"), "err");
  assert.equal(watchTone("ok"), "ok");
  assert.equal(unitName("kamailio-pcscf.service"), "kamailio-pcscf");
  assert.equal(
    needsAttention([{ state: "ok" }, { state: "gave_up" }, { state: "off" }]),
    1,
  );
});
