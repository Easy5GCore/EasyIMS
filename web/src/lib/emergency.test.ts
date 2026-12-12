// Run: npm --prefix web test. The setup wizard's emergency calling
// acknowledgement (ADR-0020); mirrors internal/ims/emergency_test.go.
import { test } from "node:test";
import assert from "node:assert/strict";
import { ackSummary, deployGate, fmtAckTime, type EmergencyAck } from "./emergency.ts";

const statement = "EasyIMS does not support emergency calling.";
const none: EmergencyAck = { statement, version: 1, acknowledged: false };
const given: EmergencyAck = { statement, version: 1, acknowledged: true, by: "alice", by_id: 7, at: "2026-12-12T09:30:00Z", acked_version: 1 };
const outdated: EmergencyAck = { ...given, version: 2, acknowledged: false };

test("deploying waits for the acknowledgement to load", () => {
  const g = deployGate(undefined, true);
  assert.equal(g.canDeploy, false);
  assert.equal(g.record, false);
  assert.ok(g.reason);
});

test("the checkbox is required before the first acknowledgement", () => {
  const g = deployGate(none, false);
  assert.equal(g.canDeploy, false);
  assert.match(g.reason ?? "", /no emergency calling/);
  assert.deepEqual(deployGate(none, true), { canDeploy: true, record: true });
});

test("a stored acknowledgement deploys without recording it again", () => {
  assert.deepEqual(deployGate(given, false), { canDeploy: true, record: false });
  assert.deepEqual(deployGate(given, true), { canDeploy: true, record: false });
});

test("a changed statement asks again", () => {
  assert.equal(deployGate(outdated, false).canDeploy, false);
  assert.deepEqual(deployGate(outdated, true), { canDeploy: true, record: true });
});

test("the summary names who acknowledged and when, in UTC", () => {
  assert.equal(fmtAckTime("2026-12-12T09:30:00Z"), "12 Dec 2026, 09:30 UTC");
  assert.equal(fmtAckTime("2026-12-12T23:59:00-05:00"), "13 Dec 2026, 04:59 UTC");
  assert.equal(fmtAckTime("garbage"), "garbage");
  assert.equal(ackSummary(given), "Acknowledged in IMS setup by alice on 12 Dec 2026, 09:30 UTC.");
  assert.match(ackSummary(none), /^Not acknowledged yet/);
  assert.match(ackSummary(outdated), /^alice acknowledged an earlier version of this statement on 12 Dec 2026, 09:30 UTC\./);
  assert.equal(ackSummary(undefined), "");
});
