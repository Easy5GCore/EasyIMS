import { test } from "node:test";
import assert from "node:assert/strict";
import { osPolicyWarning, osUpdatePending, osUpdateSummary, rebootReason, restartableCount, type OSUpdateStatus } from "./osupdates.ts";

const base: OSUpdateStatus = {
  services: [],
  reboot_required: false,
  reboot_packages: [],
  kernel_state: "current",
  microcode_pending: false,
  policy_ok: true,
  policy_problems: [],
  units: [],
};

test("a clean host has nothing pending", () => {
  assert.equal(osUpdatePending(base), false);
  assert.equal(osUpdateSummary(base), "");
  assert.equal(osPolicyWarning(base), "");
});

test("services and reboot are summarised", () => {
  const s = { ...base, services: ["mongod.service", "open5gs-amfd.service"], reboot_required: true, units: [{ unit: "mongod.service", restartable: true }, { unit: "dbus.service", restartable: false }] };
  assert.equal(osUpdateSummary(s), "2 services running on outdated libraries and a reboot is pending");
  assert.equal(osUpdateSummary({ ...base, services: ["a.service"] }), "1 service running on outdated libraries");
  assert.equal(restartableCount(s), 1);
});

test("a new kernel alone means a pending reboot", () => {
  const s = { ...base, kernel_state: "version-update", kernel_running: "7.0.0-44-generic", kernel_expected: "7.0.0-48-generic", reboot_packages: ["libc6"] };
  assert.equal(osUpdatePending(s), true);
  assert.match(rebootReason(s), /running 7\.0\.0-44-generic, installed 7\.0\.0-48-generic/);
  assert.match(rebootReason(s), /libc6/);
});

test("a changed policy warns", () => {
  const w = osPolicyWarning({ ...base, policy_ok: false, policy_problems: ["/etc/x is missing"] });
  assert.match(w, /not switched off/);
  assert.match(w, /\/etc\/x is missing/);
});
