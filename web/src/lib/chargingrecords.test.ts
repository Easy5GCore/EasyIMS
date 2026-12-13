// Run: npm --prefix web test. The Charging page's "Charged calls" view;
// mirrors internal/chargingrec (results, policies, CSV columns, limits).
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  DIRECTIONS,
  emptyFilter,
  exportHref,
  FIELDS,
  fieldText,
  filterError,
  localMidnight,
  MAX_RECORDS,
  POLICIES,
  rcLabel,
  recordQuery,
  RESULTS,
  RETENTION_DAYS,
  retentionError,
  durationLabel,
  usageLabel,
} from "./chargingrecords.ts";

const src = new URL("../../../", import.meta.url);
const goFile = (p: string) => readFileSync(new URL(p, src), "utf8");

test("every result, policy and direction of the Go side is explained", () => {
  const line = goFile("internal/chargingrec/line.go");
  const results = [...line.matchAll(/\bResult\w+\s*=\s*"(\w+)"/g)].map((m) => m[1]);
  assert.ok(results.length >= 11, "results found in line.go");
  assert.deepEqual(Object.keys(RESULTS).sort(), [...results].sort());
  const policies = [...line.matchAll(/\bPolicy\w+\s*=\s*"(\w+)"/g)].map((m) => m[1]);
  assert.deepEqual(Object.keys(POLICIES).sort(), [...policies].sort());
  for (const d of ["orig", "term", "fwd", "mo"]) assert.ok(DIRECTIONS[d], d);
  // The API's result enum is the same list.
  const api = goFile("internal/api/charging_records_handlers.go");
  const en = /query:"result" enum:"([^"]*)"/.exec(api)?.[1].split(",").filter(Boolean);
  assert.deepEqual([...(en ?? [])].sort(), [...results].sort());
  for (const r of Object.values(RESULTS)) assert.ok(r.label && r.text.length > 20);
});

test("every CSV column and record field has an explanation", () => {
  const svc = goFile("internal/chargingrec/service.go");
  const hdr = /var CSVHeader = \[\]string\{([^}]*)\}/.exec(svc)?.[1];
  assert.ok(hdr, "CSVHeader in service.go");
  const cols = [...hdr.matchAll(/"(\w+)"/g)].map((m) => m[1]);
  assert.equal(cols.length, 27);
  assert.deepEqual(FIELDS.map((f) => f.key), cols);
  for (const f of FIELDS) assert.ok(f.label && f.text.length > 10, f.key);
  assert.equal(fieldText("rc_final").includes("-1"), true);
  assert.equal(fieldText("nope"), "");
});

test("the query leaves blanks out and covers whole local days", () => {
  assert.deepEqual(recordQuery(emptyFilter()), {});
  const f = { ...emptyFilter(), subscriber: " 1334 ", from: "2026-12-01", to: "2026-12-01", mode: "chf" as const, result: "charged" as const, kind: "call" as const };
  const q = recordQuery(f);
  assert.equal(q.subscriber, "1334");
  assert.equal(q.from, new Date(2026, 11, 1).toISOString());
  assert.equal(q.to, new Date(2026, 11, 2).toISOString());
  assert.equal(q.mode, "chf");
  assert.equal(q.result, "charged");
  assert.equal(q.kind, "call");
  // The end of a month rolls over.
  assert.equal(localMidnight("2026-12-31", 1), new Date(2027, 0, 1).toISOString());
  assert.equal(localMidnight("12/31/2026"), "");
});

test("the export link carries the filter", () => {
  assert.equal(exportHref(emptyFilter()), "/api/v1/charging/records/export");
  const h = exportHref({ ...emptyFilter(), subscriber: "tel:+1", kind: "sms" });
  assert.equal(h, "/api/v1/charging/records/export?subscriber=tel%3A%2B1&kind=sms");
});

test("filter errors", () => {
  assert.equal(filterError(emptyFilter()), "");
  assert.equal(filterError({ ...emptyFilter(), from: "2026-12-02", to: "2026-12-01" }), "To is before From.");
  assert.equal(filterError({ ...emptyFilter(), from: "x" }), "From is not a date.");
  assert.match(filterError({ ...emptyFilter(), subscriber: "9".repeat(65) }), /64/);
});

test("labels", () => {
  assert.equal(rcLabel(0), "—");
  assert.equal(rcLabel(-1), "no answer");
  assert.equal(rcLabel(2001), "2001");
  assert.equal(usageLabel({ units: "seconds", used: 125 }), "2:05");
  assert.equal(usageLabel({ units: "messages", used: 1 }), "1 SMS");
  assert.equal(durationLabel(undefined), "—");
  assert.equal(durationLabel(0), "0:00");
  assert.equal(durationLabel(3725), "1:02:05");
});

test("retention limits match the server", () => {
  const svc = goFile("internal/chargingrec/service.go");
  assert.ok(svc.includes(`retention_days must be between ${RETENTION_DAYS.min} and 3,650`));
  assert.ok(svc.includes("max_records must be between 1,000 and 5,000,000"));
  assert.equal(retentionError({ retention_days: RETENTION_DAYS.def, max_records: MAX_RECORDS.def }), "");
  assert.match(retentionError({ retention_days: 0, max_records: 5000 }), /days/);
  assert.match(retentionError({ retention_days: 3651, max_records: 5000 }), /days/);
  assert.match(retentionError({ retention_days: 30, max_records: 999 }), /records/);
  assert.match(retentionError({ retention_days: 30, max_records: 5_000_001 }), /records/);
});
