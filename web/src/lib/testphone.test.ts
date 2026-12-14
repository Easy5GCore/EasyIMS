import test from "node:test";
import assert from "node:assert/strict";
import { ago, headline, ms, settingsError, stateTone, type TestPhoneSettings, type TestPhoneStatus } from "./testphone.ts";

const base: TestPhoneSettings = {
  enabled: true,
  interval_minutes: 5,
  check_sms: false,
  msisdn_a: "99900000001",
  msisdn_b: "99900000002",
  source_a: "127.77.0.1",
  source_b: "127.77.0.2",
  retention_days: 14,
};

test("ago", () => {
  const now = Date.parse("2026-12-14T12:00:00Z");
  assert.equal(ago("2026-12-14T11:59:30Z", now), "30 s ago");
  assert.equal(ago("2026-12-14T11:58:00Z", now), "2 min ago");
  assert.equal(ago("2026-12-14T09:00:00Z", now), "3 h ago");
  assert.equal(ago(undefined, now), "never");
});

test("headline", () => {
  const now = Date.parse("2026-12-14T12:00:00Z");
  const st = (state: string, ok: boolean) =>
    ({ state, last: { finished_at: "2026-12-14T11:58:00Z", ok, failed_label: "Call answered" } }) as unknown as TestPhoneStatus;
  assert.equal(headline(st("ok", true), now), "Test call OK 2 min ago");
  assert.equal(headline(st("failing", false), now), "Test call failed 2 min ago: Call answered");
  assert.equal(headline({ state: "disabled" } as TestPhoneStatus, now), "Test phone is off");
  assert.equal(stateTone("failing"), "err");
});

test("ms", () => {
  assert.equal(ms(84), "84 ms");
  assert.equal(ms(1234), "1.2 s");
});

test("settingsError", () => {
  assert.equal(settingsError(base), "");
  assert.match(settingsError({ ...base, interval_minutes: 0 }), /interval/);
  assert.match(settingsError({ ...base, msisdn_b: base.msisdn_a }), /different numbers/);
  assert.match(settingsError({ ...base, msisdn_a: "+4915" }), /digits/);
  assert.match(settingsError({ ...base, source_a: "10.0.0" }), /IPv4/);
  assert.match(settingsError({ ...base, source_b: base.source_a }), /different source/);
});
