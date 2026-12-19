import { test } from "node:test";
import assert from "node:assert/strict";
import { nextRebootPoll, rebootConfirmed, rebootPending, rebootPollMessage, startRebootPoll, type RebootPoll } from "./reboot.ts";
import type { OSUpdateStatus } from "./osupdates.ts";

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

test("the reboot button needs the word typed", () => {
  assert.equal(rebootConfirmed(""), false);
  assert.equal(rebootConfirmed("reboo"), false);
  assert.equal(rebootConfirmed("reboot now"), false);
  assert.equal(rebootConfirmed("reboot"), true);
  assert.equal(rebootConfirmed("  Reboot "), true);
});

test("a pending reboot comes from the flag, a new kernel or microcode", () => {
  assert.equal(rebootPending(base), false);
  assert.equal(rebootPending({ ...base, reboot_required: true }), true);
  assert.equal(rebootPending({ ...base, kernel_state: "abi-update" }), true);
  assert.equal(rebootPending({ ...base, kernel_state: "version-update" }), true);
  assert.equal(rebootPending({ ...base, microcode_pending: true }), true);
  assert.equal(rebootPending({ ...base, services: ["a.service"] }), false);
});

test("the overlay waits for the host to go down, then to come back", () => {
  let s = startRebootPoll();
  s = nextRebootPoll(s, true); // still up: not down yet
  assert.equal(s.phase, "waiting-down");
  s = nextRebootPoll(s, false); // went down
  assert.equal(s.phase, "waiting-up");
  s = nextRebootPoll(s, false);
  assert.equal(s.phase, "waiting-up");
  s = nextRebootPoll(s, true);
  assert.equal(s.phase, "back");
  assert.equal(rebootPollMessage(s), "The host is back");
  assert.equal(nextRebootPoll(s, false), s, "back is final");
});

test("an answer before the host went down is not 'back'", () => {
  let s = startRebootPoll();
  for (let i = 0; i < 5; i++) s = nextRebootPoll(s, true);
  assert.equal(s.phase, "waiting-down");
});

test("after 60 s without going down the overlay says so and keeps polling", () => {
  let s = startRebootPoll();
  for (let i = 0; i < 19; i++) s = nextRebootPoll(s, true);
  assert.equal(rebootPollMessage(s), "Waiting for the host to go down…");
  s = nextRebootPoll(s, true);
  assert.equal(s.elapsedMs, 60_000);
  assert.equal(rebootPollMessage(s), "The host has not gone down yet");
  s = nextRebootPoll(s, false);
  assert.equal(s.phase, "waiting-up");
});

test("it gives up after 10 minutes", () => {
  let s: RebootPoll = { phase: "waiting-up", elapsedMs: 597_000 };
  s = nextRebootPoll(s, false);
  assert.equal(s.phase, "gave-up");
  assert.match(rebootPollMessage(s), /Check the host's console/);
  assert.equal(nextRebootPoll(s, true), s);
});
