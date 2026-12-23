// Run: npm --prefix web test. The cluster diagram's layout is clean in every
// shape of the cluster: the transit is one straight bar across the top that
// every node's own drop reaches and nothing else touches; every crossing is
// two lines at a right angle, drawn as a line jump on the line the rule says,
// with room around it, and there are no more of them than the fewest found;
// no two lines touch or run on top of each other or close, no line runs
// through a box, no label overlaps or strays from its line, nothing leaves
// the canvas; and every BGP session is its own line from its own core node to
// its own node of the other pair. The check itself is shown to catch each
// kind of fault.
// SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS (see cluster.ts).
import { test } from "node:test";
import assert from "node:assert/strict";
import { clusterView, type ClusterBGPSession, type ClusterModel, type ClusterPair } from "./cluster.ts";
import { B_SIDE, CW, cardId, checkLayout, layoutCluster, ROUTE_KEYS, type ClusterLayout, type LJump, type LPath, type Pt } from "./clusterlayout.ts";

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

const HERES = [null, { kind: "core" as const, node: "a" }, { kind: "dns" as const, node: "b" }];

/** The fewest crossings found for the whole cluster with every session drawn (two is the least any drawing could have; see clusterlayout.ts). */
const MIN_CROSSINGS = 3;

const layouts = (): [string, ClusterLayout][] => shapes().flatMap(([name, m]) => HERES.map((here): [string, ClusterLayout] => [`${name} (here: ${here ? `${here.kind} ${here.node}` : "none"})`, layoutCluster(clusterView(m, NOW, here))]));

const everySession = (): ClusterModel => {
  const m = full();
  m.bgp = [...all4("ims"), ...all4("dns")];
  return m;
};

test("the drawing is clean in every shape and from every host: one bar every node drops to, every crossing a line jump, no overlaps, nothing off the canvas", () => {
  const all = layouts();
  assert.equal(all.length, 9 * 3);
  for (const [name, L] of all) {
    const r = checkLayout(L);
    assert.deepEqual(r.faults, [], name);
    assert.ok(r.crossings <= MIN_CROSSINGS, `${name}: ${r.crossings} crossings`);
    assert.equal(L.jumps.length, r.crossings, name);
  }
  const r = checkLayout(layoutCluster(clusterView(everySession(), NOW)));
  assert.ok(r.crossings <= MIN_CROSSINGS, `${r.crossings} crossings`);
});

test("the transit is one straight bar across the top: the router over it, every node's own drop reaching it, and nothing else touching it", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const t = L.paths.filter((p) => p.kind === "transit");
  assert.equal(t.length, 1);
  assert.equal(t[0].pts.length, 2);
  const [[x1, y], [x2, y2]] = t[0].pts;
  assert.equal(y, y2);
  // Above every header and card, under the router; the riser straight down from the router onto it.
  for (const b of L.boxes.filter((x) => x.kind === "card" || x.kind === "head")) assert.ok(b.y > y, b.id);
  assert.ok(L.router.y + L.router.h < y && L.router.x > x1 && L.router.x + L.router.w < x2);
  const [r0, r1] = L.riser.pts;
  assert.deepEqual([r0, r1], [
    [r0[0], L.router.y + L.router.h],
    [r0[0], y],
  ]);
  assert.ok(Math.abs(r0[0] - (L.router.x + L.router.w / 2)) < 1);
  // The columns left to right: EasyIMS, the core, EasyDNS, the ePDG; Node A over Node B.
  const col = (k: string) => L.cards.filter((c) => c.kind === k);
  const order = ["ims", "core", "dns", "epdg"].map((k) => col(k)[0].box.x);
  assert.deepEqual([...order].sort((m, n) => m - n), order);
  for (const k of ["ims", "core", "dns", "epdg"]) {
    const [a, b] = col(k);
    assert.ok(a.id === "a" && b.id === "b" && a.box.x === b.box.x && a.box.y + a.box.h < b.box.y, k);
  }
  // Every node drops onto the bar by its own line: Node A straight up from its top, Node B out of its side and up beside its column.
  for (const c of L.cards) {
    assert.ok(c.onTransit && c.drop && c.tap, c.box.id);
    const pts = c.drop!.pts;
    assert.deepEqual(c.tap, pts[pts.length - 1]);
    assert.ok(c.tap![1] === y && c.tap![0] > x1 && c.tap![0] < x2, c.box.id);
    if (c.id === "a") assert.deepEqual(pts, [[pts[0][0], c.box.y], [pts[0][0], y]], c.box.id);
    else {
      const side = B_SIDE[c.kind];
      const edge = side < 0 ? c.box.x : c.box.x + CW;
      assert.equal(pts.length, 3, c.box.id);
      assert.equal(pts[0][0], edge, c.box.id);
      assert.ok(side < 0 ? pts[1][0] < c.box.x : pts[1][0] > c.box.x + CW, c.box.id);
      assert.equal(pts[1][0], pts[2][0], c.box.id);
    }
  }
  assert.equal(new Set(L.cards.map((c) => c.tap![0])).size, L.cards.length);
  // Nothing else meets the bar but by a line jump over it (the line round its left end passes it by).
  const overBar = L.jumps.filter((j) => j.over === "transit");
  for (const p of L.paths.filter((x) => x.kind === "bgp" || x.kind === "pair"))
    for (let i = 0; i + 1 < p.pts.length; i++) {
      const [a, b] = [p.pts[i], p.pts[i + 1]];
      if (Math.min(a[1], b[1]) < y && Math.max(a[1], b[1]) > y && a[0] >= x1 && a[0] <= x2) assert.ok(overBar.some((j) => j.on === p.id && Math.abs(j.at[1] - y) < 0.5 && Math.abs(j.at[0] - a[0]) < 0.5), `${p.id} crosses the bar without a jump`);
      assert.ok(a[1] !== y && b[1] !== y, `${p.id} touches the bar`);
    }
});

test("every crossing is a line jump on the line the rule says: a BGP line over a drop or the bar, the horizontal one of two BGP lines", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const r = checkLayout(L);
  assert.deepEqual(r.faults, []);
  assert.equal(r.crossings, 3);
  assert.deepEqual(
    L.jumps.map((j) => [j.on, j.over]).sort(),
    [
      ["bgp:dns:ba", "bgp:dns:ab"],
      ["bgp:ims:aa", "drop:core:b"],
      ["bgp:ims:ab", "transit"],
    ],
  );
  // Without EasyDNS, only EasyIMS's two: a pair that is not there has no lines to cross.
  const m = full();
  m.pairs = m.pairs!.map((p) => (p.kind === "dns" ? { kind: "dns", product: "EasyDNS", state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" } : p));
  const L2 = layoutCluster(clusterView(m, NOW));
  assert.deepEqual(
    L2.jumps.map((j) => [j.on, j.over]).sort(),
    [
      ["bgp:ims:aa", "drop:core:b"],
      ["bgp:ims:ab", "transit"],
    ],
  );
  assert.deepEqual(checkLayout(L2), { faults: [], crossings: 2 });
});

test("every BGP session is its own line, from its own core node to its own node of the other pair", () => {
  const m = full();
  m.bgp = [...all4("ims"), session("a", "dns", "b", "Idle")];
  const L = layoutCluster(clusterView(m, NOW));
  assert.deepEqual(ROUTE_KEYS, ["ims:aa", "ims:ab", "ims:ba", "ims:bb", "dns:aa", "dns:ab", "dns:ba", "dns:bb"]);
  assert.deepEqual(
    L.bgp.map((b) => [b.id, b.path.ends]),
    ROUTE_KEYS.map((k) => [`bgp:${k}`, [cardId("core", k[4] as "a" | "b"), cardId(k.slice(0, 3) as "ims" | "dns", k[5] as "a" | "b")]]),
  );
  // Each line carries its own state, and its own label.
  assert.deepEqual(
    L.bgp.filter((b) => b.peer === "dns").map((b) => [b.s.title, b.s.detail, b.s.tone]),
    [
      ["Core A \u2192 DNS A", "Not Configured", "neutral"],
      ["Core A \u2192 DNS B", "Down: Idle", "err"],
      ["Core B \u2192 DNS A", "Not Configured", "neutral"],
      ["Core B \u2192 DNS B", "Not Configured", "neutral"],
    ],
  );
  assert.deepEqual(
    L.bgp.map((b) => b.label.of),
    L.bgp.map((b) => b.id),
  );
  // The live one: the active core node (b) with EasyIMS's active node (a).
  assert.deepEqual(
    L.bgp.filter((b) => b.s.live).map((b) => b.id),
    ["bgp:ims:ba"],
  );
  // EasyIMS's sessions leave the core's left side, EasyDNS's its right.
  const core = L.cards.find((c) => c.kind === "core" && c.id === "a")!.box;
  for (const b of L.bgp) assert.equal(b.path.pts[0][0], b.peer === "ims" ? core.x : core.x + CW, b.id);
  assert.deepEqual(checkLayout(L).faults, []);
});

test("a pair that is not set up has no BGP lines; a single node's empty slot has no line and no drop", () => {
  const m = full();
  m.pairs = m.pairs!.map((p) => (p.kind === "dns" ? { kind: "dns", product: "EasyDNS", state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" } : p.kind === "ims" ? single(p) : p));
  m.bgp = [session("a", "ims", "a", "Established", 60), session("b", "ims", "a", "Established", 60)];
  const L = layoutCluster(clusterView(m, NOW));
  assert.deepEqual(
    L.bgp.map((b) => b.id),
    ["bgp:ims:aa", "bgp:ims:ba"],
  );
  assert.equal(L.cards.length, 8);
  const empty = L.cards.find((c) => c.kind === "ims" && c.id === "b")!;
  assert.deepEqual([empty.onTransit, empty.drop, empty.tap], [false, undefined, undefined]);
  assert.equal(L.paths.some((p) => p.ends.includes(cardId("ims", "b")) && p.kind !== "pair"), false);
  // An absent pair's nodes still drop (they are drawn, not known).
  assert.ok(L.cards.filter((c) => c.kind === "dns").every((c) => c.drop));
  const r = checkLayout(L);
  assert.deepEqual(r.faults, []);
  assert.deepEqual(
    L.jumps.map((j) => [j.on, j.over]),
    [["bgp:ims:aa", "drop:core:b"]],
  );
});

test("the check finds a broken, bent or low bar, a node without its drop or short of the bar, a line on the bar, a crossing without a jump or with it on the wrong line, too near a corner or another crossing, not at a right angle, of two lines that may not cross or of three, and a jump on nothing", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const base = { W: L.W, H: L.H, boxes: L.boxes, paths: L.paths, cards: L.cards, jumps: L.jumps };
  const tr = L.transit.path;
  const [a, b] = tr.pts;
  const y = a[1];
  const has = (found: { faults: string[] }, re: RegExp) => assert.equal(found.faults.some((p) => re.test(p)), true, `${re}\n${found.faults.join("\n")}`);
  const without = (id: string) => L.paths.filter((p) => p.id !== id);
  const path = (id: string) => L.paths.find((p) => p.id === id)!;
  const f = (p: Pt) => `\\(${Math.round(p[0])},${Math.round(p[1])}\\)`;
  // The bar in two pieces, bent, and below the cards' tops.
  const mid = (a[0] + b[0]) / 2;
  const p1 = { ...tr, pts: [a, [mid - 140, y]] as Pt[] };
  const p2 = { ...tr, id: "transit:2", pts: [[mid + 140, y], b] as Pt[] };
  has(checkLayout({ ...base, paths: [p1, p2, ...without("transit")] }), /^the transit is drawn as 2 lines, not one$/);
  has(checkLayout({ ...base, paths: [p1, ...without("transit")] }), /^line drop:\w+:\w does not reach the transit$/);
  has(checkLayout({ ...base, paths: [{ ...tr, pts: [a, [mid, y], [mid + 7, y + 7], b] }, ...without("transit")] }), /^the transit bends or breaks/);
  const low = L.cards[0].box.y + 20;
  has(checkLayout({ ...base, paths: [{ ...tr, pts: [[a[0], low], [b[0], low]] }, ...without("transit")] }), /^the transit does not run above every card$/);
  // A node without its drop, and a drop short of the bar.
  has(checkLayout({ ...base, paths: without("drop:dns:b") }), /^card:dns:b has 0 drops to the transit, not one$/);
  const d = path("drop:ims:a");
  has(checkLayout({ ...base, paths: L.paths.map((p) => (p.id === d.id ? { ...d, pts: [d.pts[0], [d.pts[1][0], y + 30]] as Pt[] } : p)) }), /^line drop:ims:a does not reach the transit$/);
  // A line ending on the bar, clear of every drop.
  const taken = [...L.cards.map((c) => c.tap![0]), L.riser.pts[0][0], ...L.jumps.map((j) => j.at[0])];
  let fx = a[0] + 40;
  while (taken.some((t) => Math.abs(t - fx) < 40)) fx += 4;
  has(checkLayout({ ...base, paths: [...L.paths, { id: "bgp:onbar", kind: "bgp", pts: [[fx, y - 40], [fx, y]], ends: [] }] }), /bgp:onbar.* touch|touch.*bgp:onbar/);
  // A crossing without its jump, and with the jump on the other line.
  const j0 = L.jumps.find((j) => j.over === "transit")!;
  const others = L.jumps.filter((j) => j !== j0);
  has(checkLayout({ ...base, jumps: others }), new RegExp(`^lines transit and ${j0.on} cross at ${f(j0.at)} without a line jump$`));
  has(checkLayout({ ...base, jumps: [...others, { at: j0.at, on: j0.over, over: j0.on }] }), new RegExp(`^the line jump at ${f(j0.at)} is on transit; the rule puts it on ${j0.on}$`));
  // A BGP line across another's bend, 8 from the corner (with its jump: the horizontal one hops).
  const ab = path("bgp:dns:ab");
  const [cx, cy] = ab.pts[1];
  const near: LPath = { id: "bgp:near", kind: "bgp", pts: [[cx - 20, cy + 8], [cx + 20, cy + 8]], ends: [] };
  const nearJump: LJump = { at: [cx, cy + 8], on: "bgp:near", over: "bgp:dns:ab" };
  const nearFound = checkLayout({ ...base, paths: [...L.paths, near], jumps: [...L.jumps, nearJump] });
  has(nearFound, /^the crossing of bgp:dns:ab and bgp:near at .* is 8 from a corner or end of bgp:dns:ab$/);
  assert.equal(nearFound.faults.some((p) => /without a line jump|rule puts it/.test(p)), false);
  // A BGP line across another at a slant.
  const bb = path("bgp:dns:bb");
  const [bx, by] = [(bb.pts[0][0] + bb.pts[1][0]) / 2, bb.pts[0][1]];
  const slant: LPath = { id: "bgp:slant", kind: "bgp", pts: [[bx - 20, by - 30], [bx + 20, by + 30]], ends: [] };
  has(checkLayout({ ...base, paths: [...L.paths, slant], jumps: [...L.jumps, { at: [bx, by], on: "bgp:dns:bb", over: "bgp:slant" }] }), /^the crossing of bgp:dns:bb and bgp:slant at .* is not at a right angle$/);
  // Two lines that may not cross at all: a pair line across the bar.
  const pairX: LPath = { id: "pair:x", kind: "pair", pts: [[fx, y - 40], [fx, y + 12]], ends: [] };
  has(checkLayout({ ...base, paths: [...L.paths, pairX] }), /^lines transit and pair:x cross at .*: only a BGP line may cross another/);
  // A second crossing 8 from one there is, and a third line through one.
  const aa = path("bgp:ims:aa");
  const ja = L.jumps.find((j) => j.on === "bgp:ims:aa")!;
  const close: LPath = { id: "bgp:close", kind: "bgp", pts: [[ja.at[0] + 8, ja.at[1] - 30], [ja.at[0] + 8, ja.at[1] + 30]], ends: [] };
  has(checkLayout({ ...base, paths: [...L.paths, close] }), /is 8 from the crossing at/);
  const three: LPath = { id: "bgp:three", kind: "bgp", pts: [[ja.at[0] - 20, ja.at[1] - 20], [ja.at[0] + 20, ja.at[1] + 20]], ends: [] };
  has(checkLayout({ ...base, paths: [...L.paths, three] }), /more than two lines cross there/);
  // A jump where nothing crosses.
  has(checkLayout({ ...base, jumps: [...L.jumps, { at: [aa.pts[0][0] - 120, aa.pts[0][1]], on: aa.id, over: "transit" }] }), /^a line jump at .* where no two lines cross$/);
});

test("the check finds a line through a box, a touch, lines on top of each other or too close, a line hugging a box, an overlap, a stray label, a line off its box and anything off the canvas", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const base = { W: L.W, H: L.H, boxes: L.boxes, paths: L.paths, cards: L.cards, jumps: L.jumps };
  const has = (found: { faults: string[] }, re: RegExp) => assert.equal(found.faults.some((p) => re.test(p)), true, `${re}\n${found.faults.join("\n")}`);
  // A line through a card that is not its end.
  const cb = L.cards.find((c) => c.kind === "core" && c.id === "b")!.box;
  const through: LPath = { id: "bgp:through", kind: "bgp", pts: [[cb.x + cb.w / 2, cb.y + cb.h + 30], [cb.x + cb.w / 2, cb.y + cb.h - 30]], ends: [] };
  has(checkLayout({ ...base, paths: [...L.paths, through] }), /^line bgp:through\[0\] runs through card:core:b/);
  // Two lines that touch end to side, one on top of another, one hugging another 4 apart.
  const ln = L.bgp.find((x) => x.id === "bgp:ims:bb")!.path;
  const [m0, m1] = ln.pts;
  const mx = (m0[0] + m1[0]) / 2;
  const touch: LPath = { id: "bgp:touch", kind: "bgp", pts: [[mx, m0[1]], [mx - 60, m0[1] + 60]], ends: [] };
  has(checkLayout({ ...base, paths: [...L.paths, touch] }), /bgp:touch.* touch|touch.*bgp:touch/);
  const onTop: LPath = { id: "bgp:ontop", kind: "bgp", pts: [[mx - 30, m0[1]], [mx + 30, m0[1]]], ends: [] };
  has(checkLayout({ ...base, paths: [...L.paths, onTop] }), /run on top of each other/);
  const hug: LPath = { id: "bgp:hug", kind: "bgp", pts: [[mx - 30, m0[1] - 4], [mx + 30, m0[1] - 4]], ends: [] };
  has(checkLayout({ ...base, paths: [...L.paths, hug] }), /^lines .* run 4 apart/);
  // A line hugging a card it does not belong to, 4 under its edge.
  const hb: LPath = { id: "bgp:hugbox", kind: "bgp", pts: [[cb.x + 20, cb.y + cb.h + 4], [cb.x + cb.w - 20, cb.y + cb.h + 4]], ends: [] };
  has(checkLayout({ ...base, paths: [...L.paths, hb] }), /^line bgp:hugbox\[0\] runs 4 from card:core:b/);
  // Two labels on top of each other, and a label far from its line.
  const lab = L.bgp[0].label;
  has(checkLayout({ ...base, boxes: [...L.boxes, { ...lab, id: "label:twin" }] }), /label:twin.*overlap|overlap.*label:twin/);
  has(checkLayout({ ...base, boxes: L.boxes.map((x) => (x.id === lab.id ? { ...x, x: L.W - x.w - 1, y: L.H - x.h - 1 } : x)) }), new RegExp(`^label ${lab.id} is far from its line$`));
  // A BGP line that stops short of its card.
  const p0 = L.bgp[0].path;
  const short = { ...p0, pts: [[p0.pts[0][0] - 5, p0.pts[0][1]], ...p0.pts.slice(1)] as Pt[] };
  has(checkLayout({ ...base, paths: L.paths.map((x) => (x.id === p0.id ? short : x)) }), new RegExp(`^line ${p0.id} does not start on ${p0.ends[0]}$`));
  // Off the canvas.
  has(checkLayout({ ...base, W: L.W - 40 }), /leaves the canvas/);
});
