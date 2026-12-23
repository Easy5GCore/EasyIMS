// Run: npm --prefix web test. The cluster diagram's layout is clean in every
// shape of the cluster: no two lines cross or touch, no line runs through a
// box, no label overlaps, nothing leaves the canvas; and every BGP session is
// its own line from its own core node to its own node of the other pair.
// SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS (see cluster.ts).
import { test } from "node:test";
import assert from "node:assert/strict";
import { clusterView, type ClusterBGPSession, type ClusterModel, type ClusterPair } from "./cluster.ts";
import { cardId, checkLayout, DRAW_ORDER, layoutCluster, segments, type ClusterLayout } from "./clusterlayout.ts";

const AT = "2026-01-01T10:00:00Z";
const NOW = Date.parse(AT) + 3000;

const node = (id: string, host: string, role: string, i: number, extra: object = {}) => ({
  id,
  hostname: host,
  management: `198.51.100.${i}`,
  transit: `203.0.113.${i}`,
  loopback: `192.0.2.${100 + i}`,
  link: `192.0.2.${200 + i}`,
  role,
  answering: true,
  version: "v1.2.3",
  ...extra,
});

function pair(kind: string, name: string, i: number, extra: Partial<ClusterPair> = {}): ClusterPair {
  return {
    kind,
    product: { core: "EasyOpen5GS", ims: "EasyIMS", epdg: "EasyCore-ePDG", dns: "EasyDNS" }[kind] ?? kind,
    name,
    state: "ok",
    paired: true,
    active: "a",
    degraded: false,
    floating: [{ address: `192.0.2.${i}`, purpose: kind === "core" ? "core-nf" : kind, holder: "a" }],
    nodes: [node("a", name, "active", i, kind === "dns" ? { ns_name: "ns1.dns.example.net." } : {}), node("b", `${name}-B`, "standby", i + 1, kind === "dns" ? { ns_name: "ns2.dns.example.net." } : {})],
    health: { link_up: true, heartbeat_up: true, replication_ok: true, replication_lag_seconds: 0, last_pulse: AT },
    source: "local",
    at: AT,
    ...extra,
  };
}

function session(from: string, to: string, toNode: string, state: string, upS = 0, sent = 3): ClusterBGPSession {
  return { from: { pair: "core", node: from }, to: { pair: to, node: toNode }, address: `192.0.2.${toNode === "a" ? 150 : 151}`, state, up_since: upS ? new Date(Date.parse(AT) - upS * 1000).toISOString() : null, prefixes_sent: sent, prefixes_received: 1 };
}

const all4 = (to: string, state = "Established"): ClusterBGPSession[] => ["a", "b"].flatMap((f) => ["a", "b"].map((t) => session(f, to, t, state, 2 * 86400 + 21 * 3600 + 7, 12)));

/** The whole cluster, every pair a working pair; the core peers with EasyIMS (all Established), EasyDNS not configured. */
function full(): ClusterModel {
  const core = pair("core", "CORE-00101", 10, {
    active: "b",
    floating: [1, 2, 3, 4, 5, 6, 7, 8, 9].map((i) => ({ address: `192.0.2.${10 + i}`, purpose: "core-nf", holder: "b" })),
  });
  return {
    schema: "easycore.cluster/v1",
    at: AT,
    reporter: "b",
    pairs: [
      core,
      pair("ims", "IMS-00101", 20, { source: "link" }),
      pair("epdg", "EPDG-00101", 30, { source: "poll", floating: [{ address: "192.0.2.30", purpose: "epdg", holder: "a" }, { address: "192.0.2.31", purpose: "aaa", holder: "a" }] }),
      pair("dns", "DNS-00101", 40, { source: "owner", floating: [{ address: "192.0.2.60", purpose: "dns-auth", holder: "a" }, { address: "192.0.2.61", purpose: "dns-recursive", holder: "a" }] }),
    ],
    bgp: all4("ims"),
  };
}

const single = (p: ClusterPair): ClusterPair => ({ ...p, paired: false, active: "a", nodes: [{ ...(p.nodes ?? [])[0], role: "single" }], health: null });

/** Every shape the check runs over: name, model, the page's host. */
function shapes(): [string, ClusterModel | null][] {
  const out: [string, ClusterModel | null][] = [];
  out.push(["the whole cluster, EasyDNS BGP not configured", full()]);
  const dns = full();
  dns.bgp = [...all4("ims"), ...all4("dns")];
  out.push(["every session to EasyIMS and EasyDNS Established", dns]);
  const mixed = full();
  mixed.bgp = [session("a", "ims", "a", "Established", 40), session("a", "ims", "b", "OpenConfirm"), session("b", "ims", "a", "Idle"), session("b", "ims", "b", "Established", 3600 * 5 + 180), session("b", "dns", "a", "Connect"), session("b", "dns", "b", "Established", 9)];
  out.push(["some sessions down, some not configured", mixed]);
  out.push(["no cluster view", null]);
  const older = full();
  delete older.bgp;
  out.push(["an older core that leaves BGP out", older]);
  const s1 = full();
  s1.pairs = s1.pairs!.map((p) => (p.kind === "core" ? single(p) : p));
  s1.bgp = [session("a", "ims", "a", "Established", 60), session("a", "ims", "b", "Established", 60)];
  out.push(["a single-node core", s1]);
  const s2 = full();
  s2.pairs = s2.pairs!.map((p) => (p.kind === "ims" || p.kind === "dns" ? single(p) : p));
  s2.bgp = [session("a", "ims", "a", "Established", 60), session("b", "ims", "a", "Established", 60)];
  out.push(["single-node EasyIMS and EasyDNS", s2]);
  const gone = full();
  gone.pairs = gone.pairs!.map((p) => (p.kind === "dns" || p.kind === "epdg" ? { kind: p.kind, product: p.product, state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" } : p));
  out.push(["no EasyDNS and no ePDG in the stack", gone]);
  const down = full();
  down.pairs = down.pairs!.map((p) =>
    p.kind === "ims"
      ? { ...p, state: "down", reason: "neither node answers its health check over the management network, nor over the transit, for a long while now", nodes: (p.nodes ?? []).map((n) => ({ ...n, answering: false, detail: "no answer" })), health: { link_up: false, heartbeat_up: false } }
      : p.kind === "epdg"
        ? { kind: "epdg", product: "EasyCore-ePDG", state: "unknown", paired: false, degraded: false, reason: "the ePDG nodes' management addresses are not set", floating: [], nodes: [], source: "none" }
        : p,
  );
  down.bgp = all4("ims", "Active");
  out.push(["EasyIMS down, the ePDG not known, every session down", down]);
  return out;
}

const layouts = (): [string, ClusterLayout][] =>
  shapes().flatMap(([name, m]) =>
    [null, { kind: "core" as const, node: "a" }, { kind: "dns" as const, node: "b" }].map((here): [string, ClusterLayout] => [`${name} (here: ${here ? `${here.kind} ${here.node}` : "none"})`, layoutCluster(clusterView(m, NOW, here))]),
  );

test("the drawing is clean in every shape: no crossings, no overlaps, nothing off the canvas", () => {
  for (const [name, L] of layouts()) assert.deepEqual(checkLayout(L), [], name);
});

test("every BGP session is its own line, from its own core node to its own node of the other pair", () => {
  const m = full();
  m.bgp = [...all4("ims"), session("a", "dns", "b", "Idle")];
  const L = layoutCluster(clusterView(m, NOW));
  assert.deepEqual(
    L.bgp.map((b) => [b.id, b.path.ends]),
    [
      ["bgp:ims:aa", [cardId("core", "a"), cardId("ims", "a")]],
      ["bgp:ims:ab", [cardId("core", "a"), cardId("ims", "b")]],
      ["bgp:ims:ba", [cardId("core", "b"), cardId("ims", "a")]],
      ["bgp:ims:bb", [cardId("core", "b"), cardId("ims", "b")]],
      ["bgp:dns:aa", [cardId("core", "a"), cardId("dns", "a")]],
      ["bgp:dns:ab", [cardId("core", "a"), cardId("dns", "b")]],
      ["bgp:dns:ba", [cardId("core", "b"), cardId("dns", "a")]],
      ["bgp:dns:bb", [cardId("core", "b"), cardId("dns", "b")]],
    ],
  );
  // Each line carries its own state.
  assert.deepEqual(
    L.bgp.filter((b) => b.peer === "dns").map((b) => [b.s.title, b.s.detail, b.s.tone]),
    [
      ["Core A \u2192 DNS A", "Not Configured", "neutral"],
      ["Core A \u2192 DNS B", "Down: Idle", "err"],
      ["Core B \u2192 DNS A", "Not Configured", "neutral"],
      ["Core B \u2192 DNS B", "Not Configured", "neutral"],
    ],
  );
  // The live one: the active core node (b) with EasyIMS's active node (a).
  assert.deepEqual(
    L.bgp.filter((b) => b.s.live).map((b) => b.id),
    ["bgp:ims:ba"],
  );
  // The columns, left to right, and both buses: Node A on the top one, Node B on the bottom one.
  assert.deepEqual(DRAW_ORDER, ["ims", "core", "dns", "epdg"]);
  assert.deepEqual(
    L.drops.map((d) => [d.path.id, d.path.pts[d.id === "a" ? 0 : 1][1]]),
    DRAW_ORDER.flatMap((k) => [
      [`drop:${k}:a`, L.buses[0].y],
      [`drop:${k}:b`, L.bus2],
    ]),
  );
  assert.equal(L.buses.slice(1).every((b) => b.text === "Transit: Same Segment"), true);
});

test("a pair that is not set up has no BGP lines; a single node's empty slot has none either", () => {
  const m = full();
  m.pairs = m.pairs!.map((p) => (p.kind === "dns" ? { kind: "dns", product: "EasyDNS", state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" } : p.kind === "ims" ? single(p) : p));
  m.bgp = [session("a", "ims", "a", "Established", 60), session("b", "ims", "a", "Established", 60)];
  const L = layoutCluster(clusterView(m, NOW));
  assert.deepEqual(
    L.bgp.map((b) => b.id),
    ["bgp:ims:aa", "bgp:ims:ba"],
  );
  assert.equal(L.drops.some((d) => d.path.id === "drop:ims:b"), false);
});

test("the check finds a crossing, a touch, a line through a box, an overlap and a line off its box", () => {
  const L = layoutCluster(clusterView(full(), NOW));
  const base = { W: L.W, H: L.H, boxes: L.boxes, buses: L.buses };
  const core = L.cards.find((c) => c.kind === "core" && c.id === "a")!.box;
  const ims = L.cards.find((c) => c.kind === "ims" && c.id === "b")!.box;
  // A diagonal BGP line drawn straight across the gap crosses Core B to EasyIMS Node A's... any line it meets.
  const bad = { id: "bgp:bad", kind: "bgp" as const, pts: [[core.x, core.y + core.h - 30], [core.x - 40, core.y + core.h - 30], [core.x - 40, L.yB + L.ch + 40], [ims.x + ims.w, L.yB + L.ch + 40]] as [number, number][], ends: [core.id, ims.id] };
  const found = checkLayout({ ...base, paths: [...L.paths, bad] });
  assert.equal(
    found.some((p) => /^lines bgp:bad\[\d\] and bgp:ims:bb\[0\] cross/.test(p) || /^lines bgp:ims:bb\[0\] and bgp:bad\[\d\] cross/.test(p)),
    true,
    found.join("\n"),
  );
  // A line through a card that is not its end.
  const through = { id: "drop:x", kind: "drop" as const, pts: [[core.x + 100, L.buses[0].y], [core.x + 100, L.yB + 10]] as [number, number][], ends: [core.id] };
  assert.equal(
    checkLayout({ ...base, paths: [...L.paths, through] }).some((p) => p.startsWith("line drop:x[0] runs through card:core:b")),
    true,
  );
  // Two labels on top of each other.
  const lab = L.bgp[0].label;
  assert.equal(
    checkLayout({ ...base, paths: L.paths, boxes: [...L.boxes, { ...lab, id: "label:twin" }] }).some((p) => p.includes("label:twin") && p.includes("overlap")),
    true,
  );
  // A BGP line that stops short of its card.
  const short = { ...L.bgp[0].path, id: "bgp:short", pts: [[L.bgp[0].path.pts[0][0] - 5, L.bgp[0].path.pts[0][1] + 7], [L.bgp[0].path.pts[1][0], L.bgp[0].path.pts[0][1] + 7]] as [number, number][] };
  assert.equal(
    checkLayout({ ...base, paths: [...L.paths, short] }).some((p) => p === "line bgp:short does not start on card:core:a"),
    true,
  );
  // Two lines that touch end to side.
  const touch = { id: "bgp:touch", kind: "bgp" as const, pts: [[core.x, L.bgp[0].path.pts[0][1] + 4], [core.x - 60, L.bgp[0].path.pts[0][1] + 4], [core.x - 60, L.bgp[0].path.pts[0][1]]] as [number, number][], ends: [core.id, core.id] };
  assert.equal(
    checkLayout({ ...base, paths: [...L.paths, touch] }).some((p) => p.includes("bgp:touch") && p.includes("touch")),
    true,
  );
  // The bus is cut at its taps: a drop meets it at an end, not across it.
  const segs = segments(L).filter((s) => s.owner === "bus:top");
  assert.equal(segs.length, L.buses[0].taps.length + 1);
});
