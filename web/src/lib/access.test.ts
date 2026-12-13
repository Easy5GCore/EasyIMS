// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  ACCESSES,
  accessSummary,
  formatAccessParam,
  isAccessSource,
  noPolicyText,
  parseAccessParam,
  policyText,
  sourceLabel,
  sourceTitle,
  serviceLabel,
  toggleAccess,
  type Access,
} from "./access.ts";
import { patchTraceSearch, validateTraceSearch } from "./tracesearch.ts";
import { explain, lookup } from "./explain/engine.ts";

test("access URL parameter: codes, service names, lists, junk", () => {
  assert.deepEqual(parseAccessParam("nr,wifi"), ["nr", "wifi"]);
  assert.deepEqual(
    parseAccessParam("wifi,nr"),
    ["nr", "wifi"],
    "display order",
  );
  assert.deepEqual(parseAccessParam("VoWiFi, VoLTE"), ["lte", "wifi"]);
  assert.deepEqual(parseAccessParam("Wi-Fi"), ["wifi"]);
  assert.deepEqual(parseAccessParam(["lte", "nr,lte"]), ["nr", "lte"]);
  assert.deepEqual(parseAccessParam("5g,,gsm"), []);
  assert.deepEqual(parseAccessParam(undefined), []);
  assert.deepEqual(parseAccessParam(42), []);
  assert.equal(formatAccessParam([]), undefined);
  assert.equal(formatAccessParam(["wifi", "lte", "nr"]), "nr,lte,wifi");
  for (const a of ACCESSES)
    assert.deepEqual(
      parseAccessParam(formatAccessParam([a])),
      [a],
      `${a} round trip`,
    );
});

test("toggling an access chip", () => {
  let v: Access[] = [];
  v = toggleAccess(v, "wifi");
  assert.deepEqual(v, ["wifi"]);
  v = toggleAccess(v, "nr");
  assert.deepEqual(v, ["nr", "wifi"]);
  v = toggleAccess(v, "wifi");
  assert.deepEqual(v, ["nr"]);
  v = toggleAccess(v, "nr");
  assert.deepEqual(v, []);
});

test("trace URL state: kept, normalised, cleared", () => {
  assert.deepEqual(
    validateTraceSearch({
      kind: "call",
      status: 403,
      access: "VoWiFi,nr",
      x: "y",
    }),
    {
      kind: "call",
      status: "403",
      access: "nr,wifi",
    },
  );
  assert.deepEqual(validateTraceSearch({ access: "bogus", kind: "" }), {});
  assert.deepEqual(validateTraceSearch({ access: ["lte"] }), { access: "lte" });
  assert.deepEqual(
    patchTraceSearch({ kind: "call", access: "nr" }, { access: "" }),
    { kind: "call" },
  );
  assert.deepEqual(
    patchTraceSearch({ kind: "call" }, { access: "nr,wifi", status: "failed" }),
    {
      kind: "call",
      status: "failed",
      access: "nr,wifi",
    },
  );
  assert.deepEqual(
    patchTraceSearch({ kind: "call", status: "ok" }, { kind: "" }),
    { status: "ok" },
  );
});

test("a dialog's access summary", () => {
  assert.deepEqual(
    accessSummary(["wifi"], ["nr"], "call").text,
    "VoWiFi → VoNR",
  );
  assert.deepEqual(accessSummary(["wifi"], ["nr"], "call").groups, [
    ["wifi"],
    ["nr"],
  ]);
  assert.equal(accessSummary(["nr"], ["nr"], "call").text, "VoNR");
  assert.equal(accessSummary(["nr"], [], "call").text, "VoNR");
  assert.match(accessSummary(["nr"], [], "call").title, /caller is on 5G NR/);
  assert.equal(accessSummary([], ["lte"], "call").text, "VoLTE");
  assert.match(
    accessSummary([], ["lte"], "call").title,
    /^The called party is on LTE/,
  );
  assert.equal(
    accessSummary(["nr", "wifi"], ["lte"], "call").text,
    "VoNR + VoWiFi → VoLTE",
  );
  assert.equal(accessSummary(["wifi"], [], "registration").text, "VoWiFi");
  assert.match(
    accessSummary(["wifi"], [], "registration").title,
    /^Registered over Wi-Fi/,
  );
  assert.match(
    accessSummary(["nr"], ["wifi"], "message").title,
    /sender is on 5G NR, the recipient on Wi-Fi/,
  );
  assert.deepEqual(accessSummary([], [], "call"), {
    groups: [],
    text: "",
    title: "",
  });
  assert.deepEqual(accessSummary(undefined, undefined), {
    groups: [],
    text: "",
    title: "",
  });
  assert.equal(
    accessSummary(["5g", "nr"], [], "call").text,
    "VoNR",
    "unknown values ignored",
  );
});

test("every access word the trace shows is explained", () => {
  const shown = new Set<string>(["Access", "—", "dialog", "earlier"]);
  for (const a of ACCESSES) {
    shown.add(a);
    shown.add(serviceLabel[a]);
  }
  // Every summary the list can show: each side empty, one access or two.
  const sides: Access[][] = [[]];
  for (const a of ACCESSES) {
    sides.push([a]);
    for (const b of ACCESSES) if (b !== a) sides.push([a, b]);
  }
  for (const kind of [
    "call",
    "registration",
    "message",
    "subscription",
    "other",
  ])
    for (const mo of sides)
      for (const mt of sides) {
        const t = accessSummary(mo, mt, kind).text;
        if (t) shown.add(t);
      }
  const unexplained = [...shown].filter((w) => !lookup("access", w));
  assert.deepEqual(unexplained, [], "access words without an explanation");
  assert.equal(
    explain("access", "VoWiFi → VoNR").title,
    "VoWiFi → VoNR: the two sides on different accesses",
  );
  assert.equal(
    lookup("access", "VoNR + VoWiFi → VoLTE")?.entry.id,
    "access.mixed",
  );
  assert.equal(lookup("access", "VoNR + VoWiFi")?.entry.id, "access.several");
  assert.equal(lookup("access", "VoNR")?.entry.id, "access.nr");
  assert.equal(lookup("access", "earlier")?.entry.id, "access.from.earlier");
  assert.equal(lookup("access", "VoGSM"), undefined);
});

test("access source and the packet core's report read in plain words", () => {
  for (const s of ["sip", "rx", "n5", "none"] as const) {
    assert.ok(isAccessSource(s));
    assert.ok(sourceLabel[s] && sourceTitle[s].endsWith("."));
  }
  assert.ok(!isAccessSource("x"));
  assert.equal(
    policyText({
      source: "rx",
      at: "2026-12-13T10:00:00Z",
      access: "wifi",
      access_type: "Non-3GPP-EPS (6)",
      rat_type: "WLAN (0)",
      access_gateway: "192.0.2.7",
    }),
    "Wi-Fi · Non-3GPP-EPS (6) · WLAN (0) · gateway 192.0.2.7",
  );
  assert.equal(
    policyText({ source: "rx", at: "2026-12-13T10:00:00Z", user_location: "8200f110" }),
    "no access named · location 8200f110",
  );
  assert.match(noPolicyText, /Open5GS/);
});
