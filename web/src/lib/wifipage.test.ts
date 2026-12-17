// Run: npm --prefix web test. The Wi-Fi Calling page (ADR-0028): its nav
// entry and route, its sections, the fields its settings are saved to, its
// setup checklist and the links into it from the rest of the GUI.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import {
  checklist,
  checklistSteps,
  epdgLabel,
  profileBody,
  stepTitle,
  toggleAck,
  validateWiFiSearch,
  wifiBody,
  wifiSearch,
  wifiSection,
  wifiSections,
  worst,
} from "./wifipage.ts";

const src = new URL("../", import.meta.url);
const read = (rel: string) => readFileSync(new URL(rel, src), "utf8");
const spec = JSON.parse(readFileSync(new URL("../../api/openapi.json", src), "utf8")) as {
  paths: Record<string, Record<string, { operationId: string; requestBody?: unknown }>>;
  components: { schemas: Record<string, { properties: Record<string, unknown>; required?: string[] }> };
};
const props = (schema: string) =>
  Object.keys(spec.components.schemas[schema].properties)
    .filter((k) => k !== "$schema")
    .sort();

/* ---------- nav entry and route ---------- */

test("nav: Wi-Fi Calling sits with the PSTN, SMS, MMS and MMTel pages, for config.read", () => {
  const shell = read("components/layout/AppShell.tsx");
  const nav = [...shell.matchAll(/to: "(\/[^"]*)",\s*label: "([^"]+)",[\s\S]*?(?:perm: "([^"]+)")?,?\s*}/g)].map(
    (m) => ({ to: m[1], label: m[2], perm: m[3] }),
  );
  const at = (to: string) => nav.findIndex((n) => n.to === to);
  const wifi = nav[at("/wifi")];
  assert.ok(wifi, "no /wifi entry in the main navigation");
  assert.equal(wifi.label, "Wi-Fi Calling");
  assert.equal(wifi.perm, "config.read");
  assert.deepEqual(
    nav.slice(at("/pstn"), at("/wifi") + 1).map((n) => n.to),
    ["/pstn", "/sms", "/mms", "/mmtel", "/wifi"],
  );
});

test("route: /wifi takes ?section= through validateWiFiSearch", () => {
  const router = read("router.tsx");
  assert.match(router, /path: "\/wifi",\s*component: WiFiPage,\s*validateSearch: validateWiFiSearch,/);
});

/* ---------- sections and links into them ---------- */

test("sections: status, settings, checklist, then review and deploy", () => {
  assert.deepEqual(
    wifiSections.map((s) => s.title),
    ["Overview", "Core and ePDG", "Call QoS", "ePDG check", "Setup checklist", "Review", "Deploy"],
  );
});

test("?section= opens a linkable section; Review, Deploy and unknown values open the Overview", () => {
  for (const k of ["core", "qos", "check", "checklist"] as const) {
    assert.equal(wifiSection(k), k);
    assert.deepEqual(validateWiFiSearch({ section: k }), { section: k });
    assert.deepEqual(wifiSearch(k), { section: k });
  }
  for (const v of ["review", "deploy", "settings", 3, undefined, "overview"]) {
    assert.equal(wifiSection(v), "overview");
    assert.deepEqual(validateWiFiSearch({ section: v }), {});
  }
  assert.deepEqual(wifiSearch("overview"), {});
});

test("page: every section is rendered, with the status from /ims/health", () => {
  const page = read("routes/wifi.tsx");
  for (const s of wifiSections) {
    assert.ok(page.includes(`section === "${s.key}"`), `section ${s.key} is never rendered`);
  }
  // Status: Wi-Fi registrations now, refused registrations with the fix,
  // the ePDG check, the access split — the components Health uses.
  for (const c of ["useHealth(", "<AccessCounts", "<AccessTable", "<WrongAPNPanel", "<EPDGCheck", "Phones on Wi-Fi now", "Refused on Wi-Fi"]) {
    assert.ok(page.includes(c), `the page lacks ${c}`);
  }
  // Settings go through the site draft (PUT /wifi), the page's own deploy
  // (POST /wifi/deploy) and, for on/off and the ePDG, the packet core profile.
  for (const c of ['api.PUT("/wifi"', 'api.POST("/wifi/deploy"', 'api.PUT("/packet-core/profile"', 'api.POST("/packet-core/checks")', "<ReviewStep", "<DeployStep"]) {
    assert.ok(page.includes(c), `the page lacks ${c}`);
  }
  assert.match(page, /params=\{\{ section: "ims", slug: "wifi-calling" \}\}/, "no link to the Wi-Fi Calling docs");
});

const files = (dir: URL, ext: RegExp): URL[] =>
  readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
    e.isDirectory()
      ? files(new URL(`${e.name}/`, dir), ext)
      : ext.test(e.name)
        ? [new URL(e.name, dir)]
        : [],
  );

test("links to /wifi name a section a link may open", () => {
  const bad: string[] = [];
  let seen = 0;
  for (const f of files(src, /\.(md|tsx?)$/)) {
    const text = readFileSync(f, "utf8");
    const rel = f.pathname.split("/src/")[1];
    for (const m of text.matchAll(/\/wifi\?section=([\w-]+)/g)) {
      seen++;
      if (wifiSection(m[1]) !== m[1]) bad.push(`${rel}: ${m[0]}`);
    }
    for (const m of text.matchAll(/to="\/wifi"\s+search=\{\{\s*section:\s*"([\w-]+)"/g)) {
      seen++;
      if (wifiSection(m[1]) !== m[1]) bad.push(`${rel}: ${m[0]}`);
    }
  }
  assert.ok(seen > 0, "no section links found");
  assert.deepEqual(bad, []);
});

test("deep links: Health, Overview, subscriber badges, Packet core and IMS setup lead to /wifi", () => {
  const health = read("routes/health.tsx");
  assert.match(health, /to="\/wifi"\s+search=\{\{ section: "check" \}\}/, "Health: the ePDG check hint");
  assert.match(health, /<AccessTable ues=\{a\.ues\} linkWiFi \/>/, "Health: Wi-Fi badges");
  const traffic = read("components/overview/AccessCard.tsx");
  assert.ok(traffic.includes('to="/wifi"'), "Overview: the Access card");
  assert.ok(!/to="\/health"\s+hash="wifi"/.test(traffic), "Overview still points to Health for Wi-Fi");
  const access = read("components/wifi/access.tsx");
  assert.ok(read("components/AccessBadge.tsx").includes('<Link to="/wifi"'), "access badge");
  assert.match(access, /<AccessBadge access=\{u\.access\} linked \/>/, "subscriber registrations");
  assert.match(read("routes/subscriber-detail.tsx"), /<AccessBadge key=\{a\} access=\{a\} linked \/>/, "subscriber header badges");
  assert.match(read("routes/packet-core.tsx"), /to="\/wifi"\s+search=\{\{ section: "core" \}\}/, "Packet core: the Wi-Fi row");
  const wizard = read("routes/ims-setup.tsx");
  assert.ok(wizard.includes('<Link to="/wifi"'), "IMS setup: the pointer");
  assert.ok(!wizard.includes("QoS for phones on Wi-Fi"), "IMS setup still edits the Wi-Fi settings");
});

test("no hint still sends people to IMS setup for the Wi-Fi settings", () => {
  const stale = /Packet core → Wi-Fi calling|Wi-Fi calling settings in IMS setup|set in IMS setup/;
  const bad: string[] = [];
  for (const f of files(src, /\.(md|tsx?)$/)) {
    if (f.pathname.endsWith(".test.ts")) continue;
    const rel = f.pathname.split("/src/")[1];
    const text = readFileSync(f, "utf8");
    for (const line of text.split("\n")) {
      if (stale.test(line) && /wi-?fi|epdg/i.test(line)) bad.push(`${rel}: ${line.trim().slice(0, 100)}`);
    }
  }
  assert.deepEqual(bad, []);
});

test("docs: the Wi-Fi Calling page's book icon leads to the Wi-Fi Calling docs", () => {
  const md = read("docs/ims/wifi-calling.md");
  const routes = /^routes: \[([^\]]*)\]/m.exec(md)?.[1].split(",").map((r) => r.trim()) ?? [];
  assert.ok(routes.includes("/wifi"), `routes: ${routes.join(", ")}`);
  assert.ok(md.includes("## The Wi-Fi Calling page") || md.includes("### The Wi-Fi Calling page"));
});

/* ---------- settings: one source of truth each ---------- */

test("PUT /wifi gets exactly the site's wifi fields", () => {
  const body = wifiBody({
    $schema: "/api/v1/schemas/WiFi.json",
    qos: "cellular",
    epdg_probe: { enabled: true, address: " epdg.example.net ", resolver: "192.0.2.53" },
  } as never);
  assert.deepEqual(body, {
    qos: "cellular",
    epdg_probe: { enabled: true, address: "epdg.example.net", resolver: "192.0.2.53" },
  });
  assert.deepEqual(Object.keys(body).sort(), props("WiFi"));
  assert.deepEqual(Object.keys(body.epdg_probe).sort(), props("EPDGProbe"));
  // The request body of saveWiFi is the WiFi schema, the site's wifi section.
  const op = spec.paths["/wifi"].put;
  assert.equal(op.operationId, "saveWiFi");
  assert.match(JSON.stringify(op.requestBody), /#\/components\/schemas\/WiFi"/);
  // A site saved before Wi-Fi calling: the server's defaults (DefaultWiFi).
  assert.deepEqual(wifiBody({}), { qos: "off", epdg_probe: { enabled: false, address: "", resolver: "" } });
  assert.equal(wifiBody({ qos: "bogus" }).qos, "off");
});

test("the profile PUT changes only Wi-Fi calling, the ePDG or the confirmations", () => {
  const p = {
    core: "open5gs" as const,
    version: "2.7" as const,
    volte: true,
    vonr: false,
    vowifi: false,
    epdg: "osmo" as const,
    acks: { ims_voice: { by: "admin", at: "2026-12-12T00:00:00Z" }, wifi_dns: { by: "admin", at: "2026-12-12T00:00:00Z" } },
  };
  const kept = { core: "open5gs", version: "2.7", volte: true, vonr: false };
  assert.deepEqual(profileBody(p, { vowifi: true }), { ...kept, vowifi: true, epdg: "osmo", acks: ["ims_voice", "wifi_dns"], metrics: [] });
  assert.deepEqual(profileBody(p, { epdg: "vectorcore" }), { ...kept, vowifi: false, epdg: "vectorcore", acks: ["ims_voice", "wifi_dns"], metrics: [] });
  const m = [{ nf: "mme" as const, address: "10.100.0.30:9090" }];
  assert.deepEqual(profileBody({ ...p, metrics: m }).metrics, m, "the metrics endpoints are sent back as they are");
  assert.deepEqual(profileBody(p, { metrics: m }).metrics, m);
  assert.deepEqual(profileBody(p, { acks: ["ims_voice"] }).acks, ["ims_voice"]);
  assert.equal(profileBody({ ...p, epdg: undefined, acks: null }).epdg, "vectorcore");
  assert.deepEqual(profileBody({ ...p, acks: null }).acks, []);
  assert.deepEqual(Object.keys(profileBody(p)).sort(), props("ProfileInBody"));
  assert.deepEqual(toggleAck(["ims_voice"], "wifi_dns"), ["ims_voice", "wifi_dns"]);
  assert.deepEqual(toggleAck(["ims_voice", "wifi_dns"], "wifi_dns"), ["ims_voice"]);
});

test("the Packet core page no longer edits Wi-Fi calling, and sends it back unchanged", () => {
  const pc = read("routes/packet-core.tsx");
  assert.ok(!pc.includes("update({ vowifi"), "Packet core still toggles vowifi");
  assert.ok(!pc.includes("update({ epdg"), "Packet core still picks the ePDG");
  assert.ok(pc.includes("...profileBody(p)"), "the profile PUT must carry vowifi and epdg through");
});

/* ---------- setup checklist ---------- */

const sheet = [
  { id: 1, title: "An ims APN/DNN" },
  { id: 9, key: "wifi_core", title: "Wi-Fi calling (ePDG): a core with S2b, S6b and SWx" },
  { id: 10, key: "wifi_apn", title: "Wi-Fi calling (ePDG): the ePDG's sessions use the ims APN and its pool" },
  { id: 14, key: "wifi_access", title: "Wi-Fi calling: how EasyIMS learns a phone's access" },
  { id: 11, key: "wifi_epdg", title: "Wi-Fi calling (ePDG): the ePDG's APN, P-CSCF, PGW and AAA settings" },
  { id: 12, key: "wifi_dns", title: "Wi-Fi calling (ePDG): the Wi-Fi network's DNS resolves the ePDG name" },
  { id: 13, key: "wifi_handsets", title: "Wi-Fi calling (ePDG): handsets" },
];

test("checklist: the core, the ePDG, the Wi-Fi DNS record and the handsets, with their checks", () => {
  assert.deepEqual(
    checklistSteps.map((s) => s.key),
    ["core", "epdg", "dns", "handsets"],
  );
  const steps = checklist(sheet, [
    { id: "rx", result: "pass" },
    { id: "wifi_ipv6", result: "pass" },
    { id: "wifi_apn", result: "fail" },
    { id: "wifi_epdg", result: "skip" },
    { id: "ack_wifi_dns", result: "pass" },
    { id: "ack_wifi_handsets", result: "warn" },
  ]);
  assert.deepEqual(
    steps.map((s) => [s.key, s.rows.map((r) => r.id), s.checks.map((c) => c.id), s.result, s.ack]),
    [
      ["core", [9, 10, 14], ["wifi_ipv6", "wifi_apn"], "fail", undefined],
      ["epdg", [11], ["wifi_epdg"], "skip", undefined],
      ["dns", [12], ["ack_wifi_dns"], "pass", "wifi_dns"],
      ["handsets", [13], ["ack_wifi_handsets"], "warn", "wifi_handsets"],
    ],
  );
  // Before any check run: rows, no results, except what was confirmed.
  assert.deepEqual(checklist(sheet, undefined).map((s) => s.result), [undefined, undefined, undefined, undefined]);
  assert.deepEqual(checklist(sheet, undefined, ["wifi_handsets"]).map((s) => s.result), [undefined, undefined, undefined, "pass"]);
  // The manual items exist on the server (ack_<id>).
  const go = readFileSync(new URL("../../internal/packetcore/wifi.go", src), "utf8");
  for (const s of checklistSteps) {
    for (const k of s.rows) assert.ok(go.includes(`Key: "${k}"`), `no sheet row with key ${k}`);
    if ("ack" in s) assert.ok(go.includes(`ID: "${s.ack}"`), `no manual item ${s.ack}`);
    for (const c of s.checks) {
      if (!c.startsWith("ack_")) assert.ok(go.includes(`ID: "${c}"`), `no check ${c}`);
    }
  }
});

test("checklist: step titles follow the core and the ePDG", () => {
  assert.equal(stepTitle("core", { core: "open5gs" }), "Open5GS: S2b, S6b and SWx, and the ims APN");
  assert.match(stepTitle("core", { core: "generic" }), /^The packet core/);
  assert.equal(stepTitle("epdg", { core: "open5gs", epdg: "osmo" }), "The ePDG: osmo-epdg + strongswan-epdg");
  assert.equal(stepTitle("epdg", { core: "open5gs" }), "The ePDG: vectorcore-ePDG + vectorcore-aaa");
  assert.equal(epdgLabel("generic"), "Another ePDG (standards)");
  assert.equal(worst(["pass", "warn", "pass"]), "warn");
  assert.equal(worst(["skip"]), "skip");
  assert.equal(worst([]), undefined);
});
