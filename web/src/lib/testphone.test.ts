import test from "node:test";
import assert from "node:assert/strict";
import {
  ago,
  callRequestError,
  callStateLabel,
  callStateTone,
  callTargetError,
  codecText,
  firstPacketText,
  hangupText,
  headline,
  lossText,
  ms,
  runKindLabel,
  settingsError,
  stateTone,
  subscriberSearchTerm,
  type TestPhoneSettings,
  type TestPhoneStatus,
} from "./testphone.ts";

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

test("subscriberSearchTerm", () => {
  assert.equal(subscriberSearchTerm("sip:+15550001234@ims.mnc001.mcc001.3gppnetwork.org"), "15550001234");
  assert.equal(subscriberSearchTerm("tel:+15550001234;phone-context=x"), "15550001234");
  assert.equal(subscriberSearchTerm("sip:001010000000001@ims.example"), "001010000000001");
  assert.equal(subscriberSearchTerm(" +1 (555) 000-1234 "), "15550001234");
  assert.equal(subscriberSearchTerm("0010100"), "0010100");
});

test("callTargetError", () => {
  const lines = ["99900000001", "99900000002"];
  assert.equal(callTargetError("15550001234", lines), "");
  assert.equal(callTargetError("+1 555 000 1234", lines), "");
  assert.equal(callTargetError("*86", lines), "");
  assert.equal(callTargetError("tel:+15550001234", lines), "");
  assert.equal(callTargetError("sip:001010000000001@ims.example", lines), "");
  assert.match(callTargetError("", lines), /Pick a subscriber/);
  assert.match(callTargetError("call me", lines), /Give a number/);
  assert.match(callTargetError("sip:a b@x", lines), /spaces/);
  assert.match(callTargetError("sip:@x", lines), /no user part/);
  assert.match(callTargetError("urn:service:sos", lines), /numbers and SIP/);
  assert.match(callTargetError("99900000002", lines), /test line/);
  assert.match(callTargetError("sip:99900000001@ims.example", lines), /test line/);
});

test("callRequestError", () => {
  const lines = ["99900000001"];
  const r = { line: "A" as const, target: "15550001234", duration_s: 20, ring_s: 45 };
  assert.equal(callRequestError(r, lines), "");
  assert.match(callRequestError({ ...r, duration_s: 4 }, lines), /5 to 600/);
  assert.match(callRequestError({ ...r, ring_s: 121 }, lines), /5 to 120/);
});

test("call wording", () => {
  assert.equal(callStateLabel({ state: "registering", ok: false, line: "B" }), "Registering line B");
  assert.equal(callStateLabel({ state: "ended", ok: true, line: "A" }), "Passed");
  assert.equal(callStateTone({ state: "ended", ok: false }), "err");
  assert.equal(callStateTone({ state: "answered", ok: false }), "accent");
  assert.equal(
    codecText({ name: "AMR-WB", bitrate: "12.65 kbit/s", octet_align: false, payload_type: 104, clock_rate: 16000, mode: 2 }),
    "AMR-WB 12.65 kbit/s, bandwidth-efficient (payload type 104)",
  );
  assert.equal(
    codecText({ name: "PCMA", bitrate: "64 kbit/s", octet_align: false, payload_type: 8, clock_rate: 8000, mode: 0 }),
    "PCMA 64 kbit/s (payload type 8)",
  );
  assert.equal(codecText(undefined), "not negotiated");
  assert.equal(lossText({ lost: 3, loss_percent: 1.25 }), "3 lost (1.3%)");
  assert.equal(firstPacketText({ packets: 5, first_packet_ms: -20 }), "before the answer (early media)");
  assert.equal(firstPacketText({ packets: 5, first_packet_ms: 120 }), "120 ms after the answer");
  assert.equal(firstPacketText({ packets: 0, first_packet_ms: null }), "none yet");
  assert.equal(hangupText({ hangup_by: "user", hangup_user: "alice" }), "alice, with Hang up");
  assert.equal(runKindLabel({ kind: "self_test", target: "" }), "Self-test A ↔ B");
  assert.equal(runKindLabel({ kind: "call", target: "15550001234" }), "Call to 15550001234");
  assert.equal(runKindLabel({ kind: "call", target: "", target_hidden: true }), "Call to a phone");
});

test("services request and wording", async () => {
  const m = await import("./testphone.ts");
  assert.equal(m.servicesRequestError("", 10), "Pick the subscriber to test.");
  assert.equal(m.servicesRequestError("00101000000000", 10), "Pick the subscriber to test.");
  assert.equal(m.servicesRequestError("001010000000001", 10), "");
  assert.match(m.servicesRequestError("001010000000001", 2), /3 to 30 seconds/);
  assert.match(m.servicesRequestError("001010000000001", 31), /3 to 30 seconds/);
  assert.match(m.servicesRequestError("001010000000001", 10, ["99900000001"], "99900000001"), /test line/);
  assert.equal(m.changedByText("ut:10.45.0.9"), "a phone, over XCAP (from 10.45.0.9)");
  assert.equal(m.changedByText("gui:admin"), "EasyIMS (admin)");
  assert.equal(m.changedByText("provision:"), "default provisioning");
  assert.equal(m.changedByText(""), "nobody yet");
  assert.equal(m.phoneHasUsedUt({ last_ut_at: undefined, updated_by: "ut:1.2.3.4" }), true);
  assert.equal(m.phoneHasUsedUt({ last_ut_at: undefined, updated_by: "gui:a" }), false);
  assert.equal(m.phoneHasUsedUt({ last_ut_at: "2026-12-01T00:00:00Z", updated_by: "gui:a" }), true);
  assert.equal(m.forwardLabel({ in_force: true, configured: true }), "In force");
  assert.equal(m.forwardLabel({ in_force: false, configured: true }), "Not in force");
  assert.equal(m.forwardLabel({ in_force: false, configured: false }), "Not set");
  assert.equal(m.forwardTone({ in_force: false, configured: true }), "warn");
  assert.equal(m.servicesStateLabel({ active: true, ok: false, cancelled: false }), "Running");
  assert.equal(m.servicesStateLabel({ active: true, ok: false, cancelled: true }), "Cancelling");
  assert.equal(m.servicesStateLabel({ active: false, ok: true, cancelled: false }), "Passed");
  assert.equal(m.servicesStateTone({ active: false, ok: false, cancelled: false }), "err");
  assert.equal(m.servicesProgress([{ status: "ok" }, { status: "failed" }, { status: "skipped" }]), "2 of 3 steps");
  assert.equal(m.runKindLabel({ kind: "services", target: "15125550100", target_hidden: false }), "Services test of 15125550100");
  assert.equal(m.runKindLabel({ kind: "services", target: "", target_hidden: true }), "Supplementary services test");
});

test("restoreText and evidenceRows", async () => {
  const m = await import("./testphone.ts");
  const step = (name: string, status: string) => ({ name, label: name, status, duration_ms: 0 }) as never;
  assert.match(m.restoreText({ active: true, restored: false, steps: [] }), /put back when the test ends/);
  assert.equal(m.restoreText({ active: false, restored: true, steps: [step("ss_restore", "ok")] }), "The original settings are back.");
  assert.equal(m.restoreText({ active: false, restored: true, steps: [step("ss_restore", "skipped")] }), "Nothing was changed.");
  assert.match(m.restoreText({ active: false, restored: false, steps: [step("ss_restore", "failed")] }), /NOT put back/);
  assert.deepEqual(m.evidenceRows(undefined), []);
  const rows = m.evidenceRows({
    saw_181: true,
    diversions: [{ uri: "sip:+1555@x", reason: "unconditional", counter: "1" }],
    history: [{ uri: "u", index: "1.1", cause: "302", reason: "" }],
    target_ruri: "sip:+999@x",
    diverted: true,
    items: [],
  });
  assert.equal(rows.length, 4);
  assert.ok(rows.every((r) => r.ok));
  assert.match(rows[1].value, /unconditional, counter 1/);
  assert.equal(rows[2].value, "1.1 cause 302");
  const none = m.evidenceRows({ saw_181: false, diversions: [], history: [], target_ruri: "", diverted: false, items: [] });
  assert.equal(none.length, 3);
  assert.ok(none.every((r) => !r.ok));
  assert.equal(none[2].value, "none");
});
