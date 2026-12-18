import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { ringbackToneError, toneZones } from "./ringback.ts";

test("the network can play every zone of the list, and the phone's own tone any code", () => {
  for (const z of toneZones)
    assert.equal(ringbackToneError("network", z), undefined);
  assert.equal(
    ringbackToneError(undefined, "us"),
    undefined,
    "the default is the network",
  );
  assert.match(ringbackToneError("network", "ca") ?? "", /no ringback tone/);
  assert.equal(ringbackToneError("phone", "ca"), undefined);
});

test("the zone list is the one the server has tone definitions for", () => {
  const src = readFileSync(
    new URL("../../../internal/tones/tones.go", import.meta.url),
    "utf8",
  );
  const server = [...src.matchAll(/^\t"([a-z]{2})": +"/gm)]
    .map((m) => m[1])
    .sort();
  assert.deepEqual([...toneZones].sort(), server);
});
