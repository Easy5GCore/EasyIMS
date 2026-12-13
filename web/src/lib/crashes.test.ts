// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { crashCause, toAcknowledge, type CrashLike } from "./crashes.ts";

const base: CrashLike = {
  unit: "kamailio-icscf.service",
  at: "2026-12-13T01:46:41Z",
  signal: "SIGSEGV",
  acknowledged: false,
};

test("crash cause: a signal another process sent is not a fault", () => {
  assert.equal(
    crashCause({
      ...base,
      cause: "signal",
      sender_pid: 651959,
      sender_user: "root",
    }),
    "sent by another process (PID 651959, user root), not a fault",
  );
  assert.match(
    crashCause({ ...base, cause: "fault" }),
    /^a fault in the process/,
  );
  assert.match(crashCause({ ...base, cause: "self" }), /abort/);
  assert.match(crashCause(base), /not known/);
});

test("crash acknowledgement covers the crashes not acknowledged yet", () => {
  const items = [
    { ...base, at: "2026-12-13T19:00:00Z" },
    { ...base, acknowledged: true },
  ];
  assert.deepEqual(toAcknowledge(items), [items[0]]);
});
