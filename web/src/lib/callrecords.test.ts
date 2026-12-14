// Run: npm --prefix web test. The Call records page; mirrors
// internal/callrecords (results, directions, CSV columns, limits).
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  accessLabel,
  callQuery,
  DIRECTIONS,
  durationLabel,
  emptyFilter,
  exportHref,
  FIELDS,
  filterError,
  minutesLabel,
  RESULTS,
  retentionError,
  usageRange,
} from "./callrecords.ts";

const src = new URL("../../../", import.meta.url);
const goFile = (p: string) => readFileSync(new URL(p, src), "utf8");

test("every result and direction of the Go side is explained", () => {
  const model = goFile("internal/callrecords/model.go");
  const results = [...model.matchAll(/\bResult\w+\s*=\s*"(\w+)"/g)].map((m) => m[1]);
  assert.ok(results.length >= 7);
  assert.deepEqual(Object.keys(RESULTS).sort(), [...results].sort());
  const dirs = [...model.matchAll(/\bDir\w+\s*=\s*"(\w+)"/g)].map((m) => m[1]);
  assert.deepEqual(Object.keys(DIRECTIONS).sort(), [...dirs].sort());
  const api = goFile("internal/api/call_records_handlers.go");
  const en = (name: string) =>
    new RegExp(`query:"${name}" enum:"([^"]*)"`).exec(api)?.[1].split(",").filter(Boolean) ?? [];
  assert.deepEqual(en("result").sort(), [...results].sort());
  assert.deepEqual(en("direction").sort(), [...dirs].sort());
});

test("every CSV column is a documented field", () => {
  const q = goFile("internal/callrecords/query.go");
  const header = /var CSVHeader = \[\]string\{([^}]*)\}/s.exec(q)?.[1] ?? "";
  const cols = [...header.matchAll(/"(\w+)"/g)].map((m) => m[1]);
  assert.ok(cols.length >= 20);
  assert.deepEqual(FIELDS.map((f) => f.key), cols);
  for (const f of FIELDS) assert.ok(f.label && f.text.length > 20, f.key);
});

test("the retention limits are the Go side's", () => {
  assert.equal(retentionError(365), "");
  assert.notEqual(retentionError(0), "");
  assert.notEqual(retentionError(3651), "");
  assert.notEqual(retentionError(1.5), "");
});

test("filters become queries, with dates in local time", () => {
  assert.deepEqual(callQuery(emptyFilter()), {});
  const q = callQuery({ ...emptyFilter(), number: " 555 ", from: "2026-03-01", to: "2026-03-02", result: "busy", access: "nr" });
  assert.equal(q.number, "555");
  assert.equal(new Date(q.from!).getDate(), 1);
  assert.equal(new Date(q.to!).getDate(), 3, "To is inclusive: the next midnight");
  assert.equal(q.result, "busy");
  assert.equal(filterError({ ...emptyFilter(), from: "2026-03-02", to: "2026-03-01" }), "To is before From.");
  assert.equal(filterError(emptyFilter()), "");
  assert.equal(exportHref(emptyFilter()), "/api/v1/call-records-export");
  assert.match(exportHref({ ...emptyFilter(), result: "busy" }), /^\/api\/v1\/call-records-export\?result=busy$/);
});

test("labels", () => {
  assert.equal(durationLabel(75), "1:15");
  assert.equal(durationLabel(3725), "1:02:05");
  assert.equal(durationLabel(undefined), "—");
  assert.equal(minutesLabel(90), "1.5 min");
  assert.equal(accessLabel("lte,wifi"), "LTE, Wi-Fi");
  assert.equal(accessLabel(""), "—");
  const r = usageRange(7, new Date(2026, 2, 10));
  assert.deepEqual(r, { from: "2026-03-04", to: "2026-03-10" });
});
