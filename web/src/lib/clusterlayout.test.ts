// Run: npm --prefix web test. The cluster diagram's layout is clean in every
// shape of the cluster, in both orientations: the transit is one straight
// line along every node's card (Wide: its bottom edge; Tall: its left edge)
// and into none, every port is across it from its card, no two lines cross or
// touch or run close, no line runs through a box, no label overlaps or strays
// from its line, nothing leaves the canvas; and every BGP session is its own
// line from its own core node to its own node of the other pair. The check
// itself is shown to catch each kind of fault.
// SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS (see cluster.ts).
import { test } from "node:test";
import assert from "node:assert/strict";
import { clusterView, type ClusterBGPSession, type ClusterModel, type ClusterPair } from "./cluster.ts";
import { cardId, checkLayout, layoutCluster, ORIENTATIONS, PORT_SIDE, portId, routeOf, SPINE, type ClusterLayout, type LPath, type Orientation, type Pt } from "./clusterlayout.ts";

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

const layouts = (): [string, ClusterLayout][] =>
  shapes().flatMap(([name, m]) =>
    HERES.flatMap((here) => ORIENTATIONS.map((o): [string, ClusterLayout] => [`${name} (${o}, here: ${here ? `${here.kind} ${here.node}` : "none"})`, layoutCluster(clusterView(m, NOW, here), o)])),
  );

test("the drawing is clean in every shape and both orientations: one straight transit the cards rest on, no crossings, no overlaps, nothing off the canvas", () => {
  const all = layouts();
  assert.equal(all.length, 9 * 3 * 2);
  for (const [name, L] of all) assert.deepEqual(checkLayout(L), [], name);
});

const everySession = (): ClusterModel => {
  const m = full();
  m.bgp = [...all4("ims"), ...all4("dns")];
  return m;
};

for (const o of ORIENTATIONS)
  test(`${o}: the transit is one straight line from the router along every card's edge, in order, and every port is across it from its card`, () => {
    const L = layoutCluster(clusterView(everySession(), NOW), o);
    const t = L.paths.filter((p) => p.kind === "transit");
    assert.equal(t.length, 1);
    const [a, b] = t[0].pts;
    assert.equal(t[0].pts.length, 2);
    // Wide: across (y fixed); Tall: down (x fixed). It starts on the router.
    const k = o === "wide" ? 1 : 0;
    assert.equal(a[k], b[k]);
    assert.equal(o === "wide" ? a[0] : a[1], o === "wide" ? L.router.x + L.router.w : L.router.y + L.router.h);
    // The cards in the spine's order along it, each resting on it: Wide its bottom edge on the line, Tall its left edge; the tap on that edge.
    assert.deepEqual(
      L.cards.map((c) => [c.kind, c.id]),
      SPINE[o].map((s) => [s.kind, s.id]),
    );
    const along = L.cards.map((c) => (o === "wide" ? c.box.x : c.box.y));
    assert.deepEqual([...along].sort((m, n) => m - n), along);
    for (const c of L.cards) {
      if (o === "wide") assert.ok(a[1] === c.box.y + c.box.h && c.tap[1] === a[1] && c.tap[0] > c.box.x && c.tap[0] < c.box.x + c.box.w, c.box.id);
      else assert.ok(a[0] === c.box.x && c.tap[0] === a[0] && c.tap[1] > c.box.y && c.tap[1] < c.box.y + c.box.h, c.box.id);
    }
    // The ports: on the nodes the far side's sessions meet, across the line from the card, hanging from it.
    assert.deepEqual(
      L.cards.filter((c) => c.port).map((c) => c.box.id),
      o === "wide" ? [cardId("ims", "a"), cardId("ims", "b"), cardId("core", "b"), cardId("dns", "b")] : [cardId("core", "a"), cardId("ims", "a"), cardId("ims", "b"), cardId("dns", "a"), cardId("dns", "b")],
    );
    for (const c of L.cards.filter((x) => x.port)) {
      const p = c.port!;
      if (o === "wide") assert.ok(p.y === a[1] && p.x >= c.box.x && p.x + p.w <= c.box.x + c.box.w, p.id);
      else assert.ok(p.x + p.w === a[0] && p.y >= c.box.y && p.y + p.h <= c.box.y + c.box.h, p.id);
    }
    // No other line meets it: every BGP line and pair line keeps to one side.
    const side = (p: LPath) => new Set(p.pts.map((q) => Math.sign(o === "wide" ? a[1] - q[1] : a[0] - q[0])));
    for (const p of L.paths.filter((x) => x.kind !== "transit")) assert.equal(side(p).size, 1, p.id);
  });

test("every BGP session is its own line, from its own core node to its own node of the other pair", () => {
  for (const o of ORIENTATIONS) {
    const m = full();
    m.bgp = [...all4("ims"), session("a", "dns", "b", "Idle")];
    const L = layoutCluster(clusterView(m, NOW), o);
    // On the ports' side a session meets its nodes' ports, else their cards.
    const at = (k: string, kind: "core" | "ims" | "dns", id: string) => {
      const r = routeOf(o, k.slice(0, 3) as "ims" | "dns", k.slice(4));
      return (r && !r.gap && r.side === PORT_SIDE[o] ? portId : cardId)(kind, id as "a" | "b");
    };
    assert.deepEqual(
      L.bgp.map((b) => [b.id, b.path.ends]),
      [
        ["bgp:ims:aa", [at("ims:aa", "core", "a"), at("ims:aa", "ims", "a")]],
        ["bgp:ims:ab", [at("ims:ab", "core", "a"), at("ims:ab", "ims", "b")]],
        ["bgp:ims:ba", [at("ims:ba", "core", "b"), at("ims:ba", "ims", "a")]],
        ["bgp:ims:bb", [at("ims:bb", "core", "b"), at("ims:bb", "ims", "b")]],
        ["bgp:dns:aa", [at("dns:aa", "core", "a"), at("dns:aa", "dns", "a")]],
        ["bgp:dns:ab", [at("dns:ab", "core", "a"), at("dns:ab", "dns", "b")]],
        ["bgp:dns:ba", [at("dns:ba", "core", "b"), at("dns:ba", "dns", "a")]],
        ["bgp:dns:bb", [at("dns:bb", "core", "b"), at("dns:bb", "dns", "b")]],
      ],
      o,
    );
    assert.deepEqual(
      L.bgp.filter((b) => b.path.ends[0].startsWith("port:")).map((b) => b.id),
      o === "wide" ? ["bgp:ims:ba", "bgp:ims:bb", "bgp:dns:bb"] : ["bgp:ims:aa", "bgp:ims:ab", "bgp:dns:aa", "bgp:dns:ab"],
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
  }
  // Wide: Core A's arcs above the transit, Core B's below (port to port), the neighbours across their gap; Tall: Core A's on the left (port to port), Core B's on the right.
  const side = (o: Orientation, k: string) => {
    const r = routeOf(o, k.slice(0, 3) as "ims" | "dns", k.slice(4));
    return r && !r.gap ? r.side : "gap";
  };
  const keys = ["ims:aa", "ims:ab", "ims:ba", "ims:bb", "dns:aa", "dns:ab", "dns:ba", "dns:bb"];
  assert.deepEqual(
    keys.map((k) => side("wide", k)),
    [1, "gap", -1, -1, 1, 1, "gap", -1],
  );
  assert.deepEqual(
    keys.map((k) => side("tall", k)),
    [1, 1, -1, -1, 1, 1, -1, -1],
  );
});

test("a pair that is not set up has no BGP lines; a single node's empty slot has none either, and still rests on the transit", () => {
  for (const o of ORIENTATIONS) {
    const m = full();
    m.pairs = m.pairs!.map((p) => (p.kind === "dns" ? { kind: "dns", product: "EasyDNS", state: "absent", paired: false, degraded: false, floating: [], nodes: [], source: "none" } : p.kind === "ims" ? single(p) : p));
    m.bgp = [session("a", "ims", "a", "Established", 60), session("b", "ims", "a", "Established", 60)];
    const L = layoutCluster(clusterView(m, NOW), o);
    assert.deepEqual(
      L.bgp.map((b) => b.id),
      ["bgp:ims:aa", "bgp:ims:ba"],
    );
    assert.equal(L.cards.length, 8);
    assert.equal(L.paths.some((p) => (p.ends.includes(cardId("ims", "b")) || p.ends.includes(portId("ims", "b"))) && p.kind === "bgp"), false);
    assert.equal(L.cards.find((c) => c.kind === "ims" && c.id === "b")?.port, undefined);
    assert.deepEqual(checkLayout(L), []);
  }
});

for (const o of ORIENTATIONS)
  test(`${o}: the check finds a broken transit, a transit off the cards' edges or into a card, a port on the wrong side, a crossing, a touch, a line through a box, lines too close, an overlap, a stray label and a line off its box`, () => {
    const L = layoutCluster(clusterView(everySession(), NOW), o);
    const base = { W: L.W, H: L.H, boxes: L.boxes, paths: L.paths, cards: L.cards };
    const tr = L.transit.path;
    const [a, b] = tr.pts;
    const has = (found: string[], re: RegExp) => assert.equal(found.some((p) => re.test(p)), true, `${re}\n${found.join("\n")}`);
    const without = (id: string) => L.paths.filter((p) => p.id !== id);
    // The transit in two pieces (a gap between them), and bent.
    const mid: Pt = [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2];
    const cut = o === "wide" ? 140 : 120;
    const p1 = { ...tr, id: "transit", pts: [a, o === "wide" ? [mid[0] - cut, a[1]] : [a[0], mid[1] - cut]] as Pt[] };
    const p2 = { ...tr, id: "transit:2", pts: [o === "wide" ? [mid[0] + cut, a[1]] : [a[0], mid[1] + cut], b] as Pt[] };
    has(checkLayout({ ...base, paths: [p1, p2, ...without("transit")] }), /^the transit is drawn as 2 lines, not one$/);
    has(checkLayout({ ...base, paths: [p1, ...without("transit")] }), o === "wide" ? /^the transit does not run along the bottom edge of card:/ : /^the transit does not run along the left edge of card:/);
    const bent = { ...tr, pts: [a, mid, [mid[0] + 7, mid[1] + 7], b] as Pt[] };
    has(checkLayout({ ...base, paths: [bent, ...without("transit")] }), /^the transit bends or breaks/);
    // A transit off the cards' edges (clear of them), and one moved into the cards' content.
    const shift = (d: number) => ({ ...tr, pts: tr.pts.map((q) => (o === "wide" ? [q[0], q[1] - d] : [q[0] + d, q[1]])) as Pt[] });
    const away = checkLayout({ ...base, paths: [shift(-40), ...without("transit")] });
    has(away, new RegExp(`^the transit does not run along the ${o === "wide" ? "bottom" : "left"} edge of ${L.cards[0].box.id}$`));
    assert.equal(away.some((p) => /enters the content/.test(p)), false);
    has(checkLayout({ ...base, paths: [shift(20), ...without("transit")] }), /^the transit enters the content of card:core:a$/);
    // A port moved to its card's side of the transit, and one off the line.
    const portCard = L.cards.find((c) => c.port && c.kind === "core")!;
    const pb = portCard.port!;
    const flipped = o === "wide" ? { ...pb, y: pb.y - pb.h } : { ...pb, x: pb.x + pb.w };
    has(checkLayout({ ...base, boxes: L.boxes.map((x) => (x.id === pb.id ? flipped : x)) }), new RegExp(`^port ${pb.id} is on its card's side of the transit$`));
    const loose = o === "wide" ? { ...pb, y: pb.y + 12 } : { ...pb, x: pb.x - 12 };
    has(checkLayout({ ...base, boxes: L.boxes.map((x) => (x.id === pb.id ? loose : x)) }), new RegExp(`^port ${pb.id} does not hang from the transit$`));
    // A BGP line straight across the transit.
    const core = L.cards.find((c) => c.kind === "core" && c.id === "a")!.box;
    const cross: LPath = o === "wide" ? { id: "bgp:x", kind: "bgp", pts: [[core.x - 30, core.y - 40], [core.x - 30, core.y + core.h + 40]], ends: [] } : { id: "bgp:x", kind: "bgp", pts: [[core.x - 40, core.y - 30], [core.x + core.w + 40, core.y - 30]], ends: [] };
    has(checkLayout({ ...base, paths: [...L.paths, cross] }), /^lines transit\[0\] and bgp:x\[0\] cross/);
    // A line cutting across a BGP line's long run.
    const s0 = L.bgp.find((x) => x.id === "bgp:dns:aa")!.path;
    const [q1, q2] = [s0.pts[1], s0.pts[2]];
    const [mx, my] = [(q1[0] + q2[0]) / 2, (q1[1] + q2[1]) / 2];
    const cutAcross: LPath = { id: "bgp:cut", kind: "bgp", pts: o === "wide" ? [[mx, my - 15], [mx, my + 15]] : [[mx - 15, my], [mx + 15, my]], ends: [] };
    has(checkLayout({ ...base, paths: [...L.paths, cutAcross] }), /^lines bgp:dns:aa\[1\] and bgp:cut\[0\] cross/);
    // A line through a card that is not its end.
    const cb = L.cards.find((c) => c.kind === "core" && c.id === "b")!.box;
    const through: LPath = { id: "bgp:through", kind: "bgp", pts: [[cb.x + cb.w / 2, cb.y + cb.h + 30], [cb.x + cb.w / 2, cb.y + cb.h - 30]], ends: [] };
    has(checkLayout({ ...base, paths: [...L.paths, through] }), /^line bgp:through\[0\] runs through card:core:b/);
    // Two lines that touch end to side.
    const ln = L.bgp[0].path;
    const touch: LPath = { id: "bgp:touch", kind: "bgp", pts: [ln.pts[1], [ln.pts[1][0] - 60, ln.pts[1][1] - 60]], ends: [] };
    has(checkLayout({ ...base, paths: [...L.paths, touch] }), /bgp:touch.* touch|touch.*bgp:touch/);
    // A line hugging another, 4 apart.
    const hug: LPath = { ...ln, id: "bgp:hug", pts: ln.pts.slice(1, 3).map((q) => (o === "wide" ? [q[0], q[1] - 4] : [q[0] - 4, q[1]])) as Pt[], ends: [] };
    has(checkLayout({ ...base, paths: [...L.paths, hug] }), /^lines .* run 4 apart/);
    // A line hugging a card it does not belong to, 4 off its edge.
    const hb: LPath = o === "wide" ? { id: "bgp:hugbox", kind: "bgp", pts: [[cb.x + 20, cb.y - 4], [cb.x + cb.w - 20, cb.y - 4]], ends: [] } : { id: "bgp:hugbox", kind: "bgp", pts: [[cb.x + cb.w + 4, cb.y + 20], [cb.x + cb.w + 4, cb.y + cb.h - 20]], ends: [] };
    has(checkLayout({ ...base, paths: [...L.paths, hb] }), /^line bgp:hugbox\[0\] runs 4 from card:core:b/);
    // Two labels on top of each other.
    const lab = L.bgp[0].label;
    has(checkLayout({ ...base, boxes: [...L.boxes, { ...lab, id: "label:twin" }] }), /label:twin.*overlap|overlap.*label:twin/);
    // A label far from its line.
    has(checkLayout({ ...base, boxes: L.boxes.map((x) => (x.id === lab.id ? { ...x, x: L.W - x.w - 1, y: L.H - x.h - 1 } : x)) }), new RegExp(`^label ${lab.id} is far from its line$`));
    // A BGP line that stops short of its card.
    const p0 = L.bgp[0].path;
    const short = { ...p0, pts: [[p0.pts[0][0] + (o === "wide" ? 0 : -5), p0.pts[0][1] + (o === "wide" ? -5 : 0)], ...p0.pts.slice(1)] as Pt[] };
    has(checkLayout({ ...base, paths: L.paths.map((x) => (x.id === p0.id ? short : x)) }), new RegExp(`^line ${p0.id} does not start on ${p0.ends[0]}$`));
    // Off the canvas.
    has(checkLayout({ ...base, W: L.W - 40 }), /leaves the canvas/);
  });
