// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  byGroup,
  cpuText,
  groupLogs,
  groupOf,
  groupStats,
  groupSockets,
  metricTip,
  summarize,
  unitUptime,
  type NF,
} from "./healthpage.ts";

const now = Date.parse("2026-12-15T12:00:00Z");

function fn(over: Partial<NF>): NF {
  return {
    key: "x",
    name: "X",
    component: "x",
    status: "ok",
    group: "signalling",
    units: [],
    metrics: [],
    problems: [],
    checks: [],
    listeners: [],
    logs: [],
    ...over,
  } as NF;
}

const unit = (name: string, since: string, restarts = 0) => ({
  name,
  active: "active",
  sub: "running",
  since,
  restarts,
  memory: 1,
  main_pid: 1,
  enabled: "enabled",
});

test("summarize counts health, problems, restarts and uptimes", () => {
  const s = summarize(
    [
      fn({ key: "a", units: [unit("a.service", "2026-12-15T11:00:00Z", 2)] }),
      fn({
        key: "b",
        status: "warn",
        problems: ["p1", "p2"],
        units: [unit("b.service", "2026-12-10T12:00:00Z")],
      }),
      fn({ key: "c", status: "down" }),
    ],
    now,
  );
  assert.equal(s.total, 3);
  assert.equal(s.healthy, 1);
  assert.equal(s.warn, 1);
  assert.equal(s.down, 1);
  assert.equal(s.problems.length, 2);
  assert.equal(s.restarts, 2);
  assert.equal(s.restartedUnits, 1);
  assert.equal(s.youngest?.unit, "a.service");
  assert.equal(s.youngest?.seconds, 3600);
  assert.equal(s.oldest?.unit, "b.service");
});

test("summarize counts crashes of the last 24 hours only", () => {
  const item = (at: string) => ({ at, unit: "a", acknowledged: false });
  const s = summarize(
    [
      fn({
        crashes: {
          total: 2,
          acknowledged: 0,
          units: [],
          acks: [],
          items: [item("2026-12-15T06:00:00Z"), item("2026-12-10T06:00:00Z")],
        } as unknown as NF["crashes"],
      }),
    ],
    now,
  );
  assert.equal(s.crashes24h, 1);
});

test("unitUptime needs an active unit with a start time", () => {
  const u = unit("a", "2026-12-15T11:59:00Z");
  assert.equal(unitUptime(u, now), 60);
  assert.equal(unitUptime({ ...u, active: "failed" }, now), undefined);
});

test("cpuText picks a unit", () => {
  assert.equal(cpuText(0), "");
  assert.equal(cpuText(12.34), "12.3 s");
  assert.equal(cpuText(600), "10.0 min");
  assert.equal(cpuText(7200), "2.0 h");
});

test("metricTip falls back to a sentence naming the function", () => {
  assert.ok(metricTip("Dialogs", "S-CSCF").includes("dialogs"));
  assert.ok(metricTip("Odd figure", "TAS").includes("TAS"));
  assert.ok(metricTip("Crashes (7 days)", "TAS").includes("systemd-coredump"));
});

test("groupSockets folds ports into ranges per protocol and address", () => {
  const g = groupSockets([
    { proto: "udp", addr: "10.0.0.1", port: 5100 },
    { proto: "udp", addr: "10.0.0.1", port: 5101 },
    { proto: "udp", addr: "10.0.0.1", port: 5102 },
    { proto: "udp", addr: "10.0.0.1", port: 5060 },
    { proto: "tcp", addr: "0.0.0.0", port: 22 },
    { proto: "tcp", addr: "::", port: 22 },
  ]);
  assert.deepEqual(g, [
    { proto: "tcp", addr: "*", ports: "22" },
    { proto: "udp", addr: "10.0.0.1", ports: "5060, 5100-5102" },
  ]);
});

test("groupLogs folds lines that differ only in numbers", () => {
  const l = (message: string) => ({ message, unit: "a.service" });
  const g = groupLogs([l("failed len: 10"), l("failed len: 99"), l("other")]);
  assert.equal(g.length, 2);
  assert.equal(g[0].count, 2);
});

test("byGroup puts the cards in group order, keeping the API order inside a group", () => {
  const fns = [
    fn({ key: "dns", group: "platform" }),
    fn({ key: "pcscf", group: "signalling" }),
    fn({ key: "pstn", group: "services" }),
    fn({ key: "hss", group: "subscriber" }),
    fn({ key: "monitoring", group: "platform" }),
    fn({ key: "icscf", group: "signalling" }),
    fn({ key: "media", group: "media" }),
    fn({ key: "smsc", group: "services" }),
  ];
  assert.deepEqual(
    byGroup(fns).map((f) => f.key),
    ["pcscf", "icscf", "hss", "media", "pstn", "smsc", "dns", "monitoring"],
  );
  assert.equal(fns[0].key, "dns", "the input is left as it was");
});

test("groupStats counts each group with cards, in page order", () => {
  const fns = [
    fn({ key: "dns", group: "platform" }),
    fn({ key: "pcscf", group: "signalling", status: "warn" }),
    fn({ key: "icscf", group: "signalling" }),
    fn({ key: "scscf", group: "signalling", status: "down" }),
    fn({ key: "backup", group: "platform", status: "off" }),
    fn({ key: "hss", group: "subscriber", status: "warn" }),
    fn({ key: "media", group: "media" }),
  ];
  const s = groupStats(fns);
  assert.deepEqual(
    s.map((g) => [g.key, g.count, g.bad, g.tone, g.first.key]),
    [
      ["signalling", 3, 2, "err", "pcscf"],
      ["subscriber", 1, 1, "warn", "hss"],
      ["media", 1, 0, "ok", "media"],
      ["platform", 2, 1, "neutral", "dns"],
    ],
  );
  assert.equal(s[0].title, "Signalling");
  assert.equal(groupOf({ group: "subscriber" })?.title, "Subscriber data");
});
