import { test } from "node:test";
import assert from "node:assert/strict";
import {
  accessBySub,
  filterSubs,
  noFilters,
  subStats,
  type SubRow,
} from "./subscriberlist.ts";

const sub = (imsi: string, msisdn: string, o: Partial<SubRow> = {}): SubRow => ({
  imsi,
  msisdn,
  extra_msisdns: [],
  enabled: true,
  registered: false,
  ...o,
});
const subs = [
  sub("001010000000001", "15550000001", { registered: true, iccid: "89000001" }),
  sub("001010000000002", "15550000002", { registered: true, extra_msisdns: ["15550000102"] }),
  sub("001010000000003", "15550000003", { enabled: false }),
];
const ues = [
  { impu: "sip:+15550000001@ims.example", access: "lte" as const },
  { impu: "sip:15550000102@ims.example", access: "wifi" as const },
  { impu: "sip:15550000002@ims.example", access: "nr" as const },
  { impu: "sip:19990000000@ims.example", access: "lte" as const },
];

test("accessBySub matches IMPUs to the IMSI by any of its numbers", () => {
  const m = accessBySub(subs, ues);
  assert.deepEqual(m.get("001010000000001"), ["lte"]);
  assert.deepEqual(m.get("001010000000002"), ["nr", "wifi"]);
  assert.equal(m.has("001010000000003"), false);
});

test("filters combine", () => {
  const m = accessBySub(subs, ues);
  const f = (p: object) => filterSubs(subs, { ...noFilters, ...p }, m).map((s) => s.imsi.slice(-1));
  assert.deepEqual(f({}), ["1", "2", "3"]);
  assert.deepEqual(f({ q: "89000001" }), ["1"]);
  assert.deepEqual(f({ q: "0102" }), ["2"]);
  assert.deepEqual(f({ reg: "registered" }), ["1", "2"]);
  assert.deepEqual(f({ reg: "unregistered" }), ["3"]);
  assert.deepEqual(f({ status: "disabled" }), ["3"]);
  assert.deepEqual(f({ access: "wifi" }), ["2"]);
  assert.deepEqual(f({ access: "lte", reg: "unregistered" }), []);
});

test("subStats counts only what the data shows", () => {
  const m = accessBySub(subs, ues);
  const s = subStats(subs, m, [
    { imsi: "001010000000001", enabled: true },
    { imsi: "001010000000002", enabled: false },
    { imsi: "999", enabled: true },
  ]);
  assert.equal(s.total, 3);
  assert.equal(s.registered, 2);
  assert.equal(s.notRegistered, 1);
  assert.equal(s.disabled, 1);
  assert.deepEqual(s.byAccess, { lte: 1, nr: 1, wifi: 1 });
  assert.equal(s.voicemail, 1);
  assert.equal(subStats(subs, m, []).voicemail, null);
});
