import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  ringbackSampleId,
  ringbackSampleURL,
  ringbackToneError,
  ringbackToneLabel,
  toneZones,
} from "./ringback.ts";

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

test("a chosen ringback tone needs no tone zone with a tone set", () => {
  assert.equal(ringbackToneError("network", "ca", "au"), undefined);
  assert.match(
    ringbackToneError("network", "ca", "") ?? "",
    /no ringback tone/,
  );
});

test("the Listen button plays the chosen tone, else the zone's", () => {
  assert.equal(ringbackSampleId("eu", "us"), "eu");
  assert.equal(ringbackSampleId("", "us"), "us");
  assert.equal(ringbackSampleId(undefined, "uk"), "uk");
  assert.equal(
    ringbackSampleURL("us"),
    "/api/v1/pstn/ringback-tones/us/sample",
  );
  assert.equal(
    ringbackToneLabel({
      id: "us",
      label: "United States / Canada",
      description: "440+480 Hz, 2 s on / 4 s off",
    }),
    "United States / Canada (440+480 Hz, 2 s on / 4 s off)",
  );
});
