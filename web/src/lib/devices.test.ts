// Run: npm --prefix web test. Device names next to subscribers: identity
// reduction and lookup, and that every table that shows a subscriber uses
// the one DeviceLabel and every access uses the one AccessBadge.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { deviceIndex, findDevice, identityOf, type DeviceInfo } from "./devices.ts";

const dev = (identity: string, last_seen: string): DeviceInfo => ({
  identity, user_agent: "ua", label: identity, recognised: true, last_seen, registered: false,
});

test("identityOf reduces numbers and URIs to the registered identity", () => {
  assert.equal(identityOf("+15550001111"), "15550001111");
  assert.equal(identityOf("sip:+15550001111@ims.example;user=phone"), "15550001111");
  assert.equal(identityOf("<tel:+15550001111>"), "15550001111");
  assert.equal(identityOf("sip:001010000000001@ims.example"), "001010000000001");
  assert.equal(identityOf(""), "");
  assert.equal(identityOf(undefined), "");
});

test("findDevice takes the newest device among a subscriber's identities", () => {
  const idx = deviceIndex([dev("001010000000001", "2026-12-01T00:00:00Z"), dev("15550001111", "2026-12-02T00:00:00Z")]);
  assert.equal(findDevice(idx, "001010000000001", "+15550001111")?.identity, "15550001111");
  assert.equal(findDevice(idx, "nobody"), undefined);
});

const read = (p: string) => readFileSync(new URL(`../${p}`, import.meta.url), "utf8");

test("every table with a subscriber shows the device, every access the one badge", () => {
  for (const f of ["routes/subscribers.tsx", "routes/subscriber-detail.tsx", "routes/calls.tsx", "routes/sms.tsx", "routes/mms.tsx", "routes/trace.tsx", "components/wifi/status.tsx", "components/wifi/access.tsx"])
    assert.match(read(f), /<DeviceLabel/, f);
  assert.match(read("routes/calls.tsx"), /<AccessBadges /);
  assert.match(read("components/trace/Access.tsx"), /<AccessBadge /);
  assert.match(read("components/wifi/status.tsx"), /<AccessBadge /);
  for (const f of ["components/wifi/access.tsx", "components/trace/Access.tsx"])
    assert.doesNotMatch(read(f), /export function AccessBadge\b/, "no second badge in " + f);
});

test("a device stored under an IMSI is found by the record numbers it was matched for", () => {
  const d = { ...dev("001010000000001", "2026-12-01T00:00:00Z"), numbers: ["15550001111"] };
  const idx = deviceIndex([d]);
  assert.equal(findDevice(idx, "+15550001111")?.identity, "001010000000001");
  assert.equal(findDevice(idx, "15559999999"), undefined);
});
