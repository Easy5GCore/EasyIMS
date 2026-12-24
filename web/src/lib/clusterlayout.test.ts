// Run: npm --prefix web test. The cluster diagram's layout is clean in every
// design, every shape of the cluster and from every host: the transit is a
// straight tube across the top above every card and one across the bottom
// below every card, Node A drops to the top one and Node B to the bottom one
// by a line of its own, and nothing else touches it; every crossing is two
// lines at a right angle, drawn as a line jump on the line the rule says, with
// room around it, and there are exactly the fewest possible (one in each gap
// beside the core where both diagonals are drawn); the gap to EasyIMS is the
// mirror image of the gap to EasyDNS; no two lines touch or run on top of
// each other or close, no line runs through a box, no label overlaps another
// label, a card, a line or a line jump, or strays from its line; every pair
// line and BGP line is labelled at both ends; nothing leaves the canvas; and
// every BGP session is its own line from its own core node to its own node of
// the other pair. The check itself is shown to catch each kind of fault.
// SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS (see cluster.ts).
import { test } from "node:test";
import assert from "node:assert/strict";
import { clusterView, type ClusterBGPSession, type ClusterModel, type ClusterPair } from "./cluster.ts";
import { CW, cardId, checkLayout, CORNER_R, DEFAULT_DESIGN, DESIGNS, JUMP_R, layoutCluster, readDesign, ROUTE_KEYS, TUBE_W, type ClusterLayout, type DesignId, type LJump, type LPath, type Pt } from "./clusterlayout.ts";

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

/** The fewest crossings any drawing can have with every session drawn: one in each gap beside the core (see clusterlayout.ts). */
const MIN_CROSSINGS = 2;

const IDS: DesignId[] = DESIGNS.map((d) => d.id);
const hereName = (here: (typeof HERES)[number]) => (here ? `${here.kind} ${here.node}` : "none");

const layouts = (): [string, ClusterLayout, ClusterModel | null][] =>
  IDS.flatMap((d) => shapes().flatMap(([name, m]) => HERES.map((here): [string, ClusterLayout, ClusterModel | null] => [`${d}: ${name} (here: ${hereName(here)})`, layoutCluster(clusterView(m, NOW, here), d), m])));

const everySession = (): ClusterModel => {
  const m = full();
  m.bgp = [...all4("ims"), ...all4("dns")];
  return m;
};

/** gapsCrossed is how many gaps beside the core have both diagonals drawn: each must cross exactly once. */
const gapsCrossed = (L: ClusterLayout) => ["ims", "dns"].filter((p) => L.bgp.some((b) => b.id === `bgp:${p}:ab`) && L.bgp.some((b) => b.id === `bgp:${p}:ba`)).length;

test("the designs: Straight, Curves and Metro, Metro by default", () => {
  assert.deepEqual(
    DESIGNS.map((d) => [d.id, d.name]),
    [
      ["straight", "Straight"],
      ["curves", "Curves"],
      ["metro", "Metro"],
    ],
  );
  assert.equal(DEFAULT_DESIGN, "metro");
  assert.equal(layoutCluster(clusterView(everySession(), NOW)).design, "metro");
  for (const d of DESIGNS) assert.match(d.title, new RegExp(`^${d.name}: [A-Z]`));
  // What the browser kept: a design by its id, or by the number it had among the former six; anything else, Metro.
  assert.deepEqual(
    [null, "straight", "curves", "metro", "1", "5", "6", "ports", "folded", "orthogonal", "2", ""].map(readDesign),
    ["metro", "straight", "curves", "metro", "straight", "curves", "metro", "metro", "metro", "metro", "metro", "metro"],
  );
});

test("the drawing is clean in every design, every shape and from every host: the transit top and bottom, one crossing in each gap with both diagonals, every crossing a line jump, both ends of every line labelled, no overlaps, nothing off the canvas", () => {
  const all = layouts();
  assert.equal(all.length, 3 * 9 * 3);
  for (const [name, L] of all) {
    const r = checkLayout(L);
    assert.deepEqual(r.faults, [], name);
    assert.equal(r.crossings, gapsCrossed(L), name);
    assert.ok(r.crossings <= MIN_CROSSINGS, `${name}: ${r.crossings} crossings`);
    assert.equal(L.jumps.length, r.crossings, name);
  }
});

test("with every session drawn there are exactly two crossings in every design, from every host and in every shape that has the sessions: Core A's diagonal hopping Core B's in each gap", () => {
  const withAll = shapes().map(([name, m]): [string, ClusterModel | null] => {
    if (!m) return [name, m];
    const x = structuredClone(m);
    x.bgp = [...all4("ims"), ...all4("dns")];
    return [name, x];
  });
  let full8 = 0;
  for (const d of IDS)
    for (const [name, m] of withAll)
      for (const here of HERES) {
        const what = `${d}: ${name} (here: ${hereName(here)})`;
        const L = layoutCluster(clusterView(m, NOW, here), d);
        const r = checkLayout(L);
        assert.deepEqual(r.faults, [], what);
        if (L.bgp.length < 8) continue;
        full8++;
        assert.equal(r.crossings, MIN_CROSSINGS, what);
        assert.deepEqual(
          L.jumps.map((j) => [j.on, j.over]).sort(),
          [
            ["bgp:dns:ab", "bgp:dns:ba"],
            ["bgp:ims:ab", "bgp:ims:ba"],
          ],
          what,
        );
      }
  assert.ok(full8 >= 3 * 4 * 3, `${full8} layouts with all eight sessions`);
});

test("in every design the gap to EasyIMS is the mirror image of the gap to EasyDNS: lines, end labels and line jumps", () => {
  const near = (a: number, b: number) => Math.abs(a - b) < 0.02;
  for (const d of IDS)
    for (const here of HERES) {
      const what = `${d} (here: ${hereName(here)})`;
      const L = layoutCluster(clusterView(everySession(), NOW, here), d);
      const core = L.cards.find((c) => c.kind === "core" && c.id === "a")!.box;
      assert.equal(L.axis, core.x + CW / 2, what);
      const mx = (x: number) => 2 * L.axis - x;
      for (const k of ["aa", "ab", "ba", "bb"]) {
        const [i, n] = [L.bgp.find((b) => b.id === `bgp:ims:${k}`)!, L.bgp.find((b) => b.id === `bgp:dns:${k}`)!];
        assert.equal(i.path.pts.length, n.path.pts.length, `${what} ${k}`);
        i.path.pts.forEach((p, j) => assert.ok(near(mx(p[0]), n.path.pts[j][0]) && near(p[1], n.path.pts[j][1]), `${what} ${k} point ${j}`));
        assert.deepEqual([i.path.round, i.path.smooth], [n.path.round, n.path.smooth], `${what} ${k}`);
        // The end labels: the same place each side of the core (the same size when the two sessions read alike).
        i.ends.forEach((e, j) => {
          const [a, b] = [e.box, n.ends[j].box];
          if (a.w === b.w && a.h === b.h) assert.ok(near(mx(a.x + a.w), b.x) && near(a.y, b.y), `${what} ${k} end ${j}`);
        });
      }
      const [ji, jn] = [L.jumps.find((j) => j.on === "bgp:ims:ab")!, L.jumps.find((j) => j.on === "bgp:dns:ab")!];
      assert.ok(near(mx(ji.at[0]), jn.at[0]) && near(ji.at[1], jn.at[1]) && near(-ji.n[0], jn.n[0]) && near(ji.n[1], jn.n[1]), what);
    }
});

test("the transit: a tube across the top and one across the bottom, each labelled at its far left, the router on the top one over the core, Node A dropping up and Node B down", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const t = L.paths.filter((p) => p.kind === "transit");
  const cards = L.cards.map((c) => c.box);
  const [top, bottom] = [L.transit.top, L.transit.bottom];
  for (const b of L.boxes.filter((x) => x.kind === "card" || x.kind === "head")) assert.ok(b.y > top, b.id);
  for (const b of cards) assert.ok(b.y + b.h < bottom, b.id);
  const right = Math.max(...cards.map((b) => b.x + b.w));
  const left = Math.min(...cards.map((b) => b.x));
  assert.equal(t.length, 2);
  assert.deepEqual(
    t.map((p) => p.pts.map((q) => q[1])),
    [
      [top, top],
      [bottom, bottom],
    ],
  );
  for (const p of t) assert.ok(p.pts[0][0] < left && p.pts[1][0] > right, p.id);
  // Each tube's label at its far left: above the top one, below the bottom one, clear of the tube.
  const [lt, lb] = L.transit.labels.map((l) => l.box);
  assert.deepEqual([lt.of, lb.of], ["transit", "transit:bottom"]);
  for (const b of [lt, lb]) assert.ok(b.x > t[0].pts[0][0] && b.x < left, b.id);
  assert.equal(lt.y + lt.h, top - TUBE_W / 2 - 6);
  assert.equal(lb.y, bottom + TUBE_W / 2 + 6);
  // The router on the top line, over the middle of the core.
  const [r0, r1] = L.riser.pts;
  assert.deepEqual([r0, r1], [
    [L.axis, L.router.y + L.router.h],
    [L.axis, top],
  ]);
  assert.ok(Math.abs(L.router.x + L.router.w / 2 - L.axis) < 1);
  // The columns: EasyIMS, the core, EasyDNS, the ePDG; Node A over Node B; Node A straight up to the top line, Node B straight down to the bottom one.
  const order = ["ims", "core", "dns", "epdg"].map((k) => L.cards.find((c) => c.kind === k)!.box.x);
  assert.deepEqual([...order].sort((m, n) => m - n), order);
  for (const c of L.cards) {
    assert.ok(c.onTransit && c.drop && c.tap, c.box.id);
    const [p, q] = c.drop!.pts;
    assert.equal(c.drop!.pts.length, 2);
    assert.ok(p[0] === q[0] && p[0] > c.box.x && p[0] < c.box.x + CW, c.box.id);
    assert.deepEqual([p[1], q[1]], c.id === "a" ? [c.box.y, top] : [c.box.y + c.box.h, bottom], c.box.id);
    assert.deepEqual(c.tap, q);
  }
  // Nothing else meets the transit: every BGP and pair line keeps between the two tubes, clear of them.
  for (const p of L.paths.filter((x) => x.kind === "bgp" || x.kind === "pair")) for (const q of p.pts) assert.ok(q[1] > top + TUBE_W / 2 + 10 && q[1] < bottom - TUBE_W / 2 - 10, p.id);
});

test("each design's diagonals: Straight from node to node at 45 degrees, Curves smooth and level at both ends, Metro level then 45 degrees with rounded joins", () => {
  const diagonals = (d: DesignId) => layoutCluster(clusterView(everySession(), NOW), d).bgp.filter((x) => x.id.endsWith("ab") || x.id.endsWith("ba"));
  for (const b of diagonals("straight")) {
    const [a, e] = b.path.pts;
    assert.equal(b.path.pts.length, 2, b.id);
    assert.ok(Math.abs(Math.abs(e[0] - a[0]) - Math.abs(e[1] - a[1])) < 0.01, b.id);
    assert.deepEqual([b.path.round, b.path.smooth], [undefined, undefined], b.id);
  }
  for (const b of diagonals("curves")) {
    const p = b.path.pts;
    assert.ok(p.length > 20 && b.path.smooth, b.id);
    // Level where it leaves and where it meets a card.
    assert.ok(Math.abs(p[1][1] - p[0][1]) < 0.5 && Math.abs(p[p.length - 2][1] - p[p.length - 1][1]) < 0.5, b.id);
  }
  for (const b of diagonals("metro")) {
    const [a, c1, c2, e] = b.path.pts;
    assert.equal(b.path.pts.length, 4, b.id);
    assert.ok(a[1] === c1[1] && c2[1] === e[1] && Math.abs(Math.abs(c2[0] - c1[0]) - Math.abs(c2[1] - c1[1])) < 0.01, b.id);
    assert.equal(b.path.round, CORNER_R);
  }
});

test("every BGP session is its own line, from its own core node to its own node of the other pair", () => {
  const m = full();
  m.bgp = [...all4("ims"), session("a", "dns", "b", "Idle")];
  const L = layoutCluster(clusterView(m, NOW));
  assert.deepEqual(
    L.bgp.map((b) => [b.id, b.path.ends]),
    ROUTE_KEYS.map((k) => [`bgp:${k}`, [cardId("core", k[4] as "a" | "b"), cardId(k.slice(0, 3) as "ims" | "dns", k[5] as "a" | "b")]]),
  );
  // Each line carries its own state, and its own label, next to the core.
  assert.deepEqual(
    L.bgp.filter((b) => b.peer === "dns").map((b) => [b.s.title, b.s.detail, b.s.tone]),
    [
      ["Core A \u2192 DNS A", "Not Configured", "neutral"],
      ["Core A \u2192 DNS B", "Down: Idle", "err"],
      ["Core B \u2192 DNS A", "Not Configured", "neutral"],
      ["Core B \u2192 DNS B", "Not Configured", "neutral"],
    ],
  );
  // Both ends labelled: the core node's end names the session and gives its state there, the far end names its node.
  assert.deepEqual(
    L.bgp.map((b) => b.ends.map((e) => [e.box.of, e.box.end])),
    L.bgp.map((b) => [
      [b.id, 0],
      [b.id, 1],
    ]),
  );
  const dnsAb = L.bgp.find((b) => b.id === "bgp:dns:ab")!;
  assert.deepEqual(
    dnsAb.ends.map((e) => [e.title, ...e.lines]),
    [
      ["Core A \u2192 DNS B", "Down: Idle", "Announces: 3"],
      ["DNS B: 192.0.2.151", "Down", "Announces: 1"],
    ],
  );
  // The live one: the active core node (b) with EasyIMS's active node (a).
  assert.deepEqual(
    L.bgp.filter((b) => b.s.live).map((b) => b.id),
    ["bgp:ims:ba"],
  );
  // EasyIMS's sessions leave the core's left side, EasyDNS's its right; each end label 14 in from its card's side.
  const core = L.cards.find((c) => c.kind === "core" && c.id === "a")!.box;
  for (const b of L.bgp) {
    const far = b.path.pts[b.path.pts.length - 1][0];
    const [c, e] = b.ends.map((x) => x.box);
    assert.equal(b.path.pts[0][0], b.peer === "ims" ? core.x : core.x + CW, b.id);
    assert.equal(b.peer === "ims" ? c.x + c.w : c.x, b.peer === "ims" ? core.x - 14 : core.x + CW + 14, b.id);
    assert.equal(b.peer === "ims" ? e.x : e.x + e.w, b.peer === "ims" ? far + 14 : far - 14, b.id);
  }
  assert.deepEqual(checkLayout(L).faults, []);
});

test("every pair line is labelled at both ends, just inside the gap below Node A and above Node B, each end saying what is at that end", () => {
  for (const d of IDS) {
    const L = layoutCluster(clusterView(everySession(), NOW), d);
    for (const { kind, lines } of L.pairLines)
      for (const pl of lines) {
        const [a, b] = pl.path.pts;
        const [ea, eb] = pl.ends.map((e) => e.box);
        assert.deepEqual([ea.of, ea.end, eb.of, eb.end], [pl.path.id, 0, pl.path.id, 1], pl.path.id);
        assert.ok(ea.y > a[1] && ea.y < a[1] + 10 && eb.y + eb.h < b[1] && eb.y + eb.h > b[1] - 10, `${d} ${pl.path.id}`);
        assert.ok(ea.x > a[0] && eb.x > b[0], pl.path.id);
        // Its middle label between the two.
        assert.ok(pl.label.y > ea.y + ea.h && pl.label.y + pl.label.h < eb.y, `${d} ${pl.path.id}`);
        assert.deepEqual(
          pl.ends.map((e) => e.text),
          pl.l.ends,
          `${kind} ${pl.l.key}`,
        );
      }
  }
  const core = layoutCluster(clusterView(everySession(), NOW)).pairLines.find((p) => p.kind === "core")!.lines;
  assert.deepEqual(
    core.map((l) => l.ends.map((e) => e.text)),
    [
      ["192.0.2.210", "192.0.2.211"],
      ["Heard: \u2014", "Heard: \u2014"],
      ["Receives", "Sends"],
    ],
  );
});

test("a pair that is not set up has no BGP lines; a single node's empty slot has no line and no drop; without the diagonals nothing crosses", () => {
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
  assert.deepEqual(checkLayout(L), { faults: [], crossings: 0 });
  assert.deepEqual(L.jumps, []);
});

const has = (found: { faults: string[] }, re: RegExp) => assert.equal(found.faults.some((p) => re.test(p)), true, `${re}\n${found.faults.join("\n")}`);
const base = (L: ClusterLayout) => ({ W: L.W, H: L.H, boxes: L.boxes, paths: L.paths, cards: L.cards, jumps: L.jumps });

test("the check finds a broken, bent or misplaced transit, a node without its drop or with its drop to the wrong line, and a line on the transit", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const B = base(L);
  const tr = L.paths.find((p) => p.id === "transit")!;
  const [a, b] = tr.pts;
  const y = a[1];
  const without = (...ids: string[]) => L.paths.filter((p) => !ids.includes(p.id));
  // The top line in two pieces, and bent.
  const mid = (a[0] + b[0]) / 2;
  const p1 = { ...tr, pts: [a, [mid - 140, y]] as Pt[] };
  const p2 = { ...tr, id: "transit:2", pts: [[mid + 140, y], b] as Pt[] };
  has(checkLayout({ ...B, paths: [p1, p2, ...without("transit")] }), /^the transit is drawn as 3 lines, not two$/);
  has(checkLayout({ ...B, paths: [p1, ...without("transit")] }), /^line drop:\w+:a does not reach the top transit line$/);
  has(checkLayout({ ...B, paths: [{ ...tr, pts: [a, [mid, y], [mid + 7, y + 7], b] }, ...without("transit")] }), /^the transit bends or breaks/);
  // The top line moved down among the cards; the bottom line gone.
  const low = L.cards[0].box.y + 20;
  has(checkLayout({ ...B, paths: [{ ...tr, pts: [[a[0], low], [b[0], low]] }, ...without("transit")] }), /^the transit has 0 lines across the top, not one$/);
  has(checkLayout({ ...B, paths: without("transit:bottom") }), /^the transit has 0 lines across the bottom, not one$/);
  // A third piece of the transit, upright between the cards.
  const cx = (L.cards[0].box.x + L.cards[0].box.w + L.cards[2].box.x) / 2;
  has(checkLayout({ ...B, paths: [...L.paths, { id: "transit:x", kind: "transit", pts: [[cx, y + 40], [cx, y + 80]], ends: [] }] }), /^the transit's piece transit:x\[0\] is not straight across the top or the bottom$/);
  // A node without its drop, a drop short of its line, and Node B's drop to the top line.
  has(checkLayout({ ...B, paths: without("drop:dns:b") }), /^card:dns:b has 0 drops to the transit, not one$/);
  const d = L.paths.find((p) => p.id === "drop:ims:a")!;
  has(checkLayout({ ...B, paths: L.paths.map((p) => (p.id === d.id ? { ...d, pts: [d.pts[0], [d.pts[1][0], y + 12]] as Pt[] } : p)) }), /^line drop:ims:a does not reach the top transit line$/);
  const db = L.paths.find((p) => p.id === "drop:epdg:b")!;
  const up = { ...db, pts: [[db.pts[0][0], L.cards.find((c) => c.box.id === "card:epdg:b")!.box.y], [db.pts[0][0], y]] as Pt[] };
  has(checkLayout({ ...B, paths: L.paths.map((p) => (p.id === db.id ? up : p)) }), /^line drop:epdg:b does not reach the bottom transit line$/);
  // A line ending on the top line, clear of every drop.
  const taken = [...L.cards.map((c) => c.tap![0]), L.riser.pts[0][0]];
  let x = a[0] + 40;
  while (taken.some((t) => Math.abs(t - x) < 40)) x += 4;
  has(checkLayout({ ...B, paths: [...L.paths, { id: "bgp:x:ax", kind: "bgp", pts: [[x, y + 40], [x, y]], ends: [] }] }), /bgp:x:ax.* touch|touch.*bgp:x:ax/);
});

test("the check finds a crossing without its jump or with it on the wrong line, too near a corner or another crossing, not at a right angle, of lines that may not cross or of three, and a jump on nothing", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const B = base(L);
  const path = (id: string) => L.paths.find((p) => p.id === id)!;
  const f = (p: Pt) => `\\(${Math.round(p[0])},${Math.round(p[1])}\\)`;
  // A crossing without its jump, and with the jump on the other line.
  const [j0] = L.jumps;
  const others = L.jumps.filter((j) => j !== j0);
  has(checkLayout({ ...B, jumps: others }), new RegExp(`^lines ${j0.on} and ${j0.over} cross at ${f(j0.at)} without a line jump$`));
  has(checkLayout({ ...B, jumps: [...others, { ...j0, on: j0.over, over: j0.on }] }), new RegExp(`^the line jump at ${f(j0.at)} is on ${j0.over}; the rule puts it on ${j0.on}$`));
  // A line from Core B across Core A's line 8 from its corner (with the jump on Core A's, as the rule says).
  const ab = path("bgp:dns:ab");
  const [cx, cy] = ab.pts[1];
  const near: LPath = { id: "bgp:x:bx", kind: "bgp", pts: [[cx - 8, cy - 20], [cx - 8, cy + 20]], ends: [] };
  const nearJump: LJump = { at: [cx - 8, cy], on: "bgp:dns:ab", over: "bgp:x:bx", n: [0, -1] };
  const nearFound = checkLayout({ ...B, paths: [...L.paths, near], jumps: [...L.jumps, nearJump] });
  has(nearFound, /^the crossing of .*bgp:dns:ab.* is 8 from a corner or end of bgp:dns:ab$/);
  assert.equal(nearFound.faults.some((p) => /without a line jump|rule puts it/.test(p)), false);
  // A line from Core B across Core A's straight line at a slant.
  const aa = path("bgp:dns:aa");
  const [mx, my] = [(aa.pts[0][0] + aa.pts[1][0]) / 2, aa.pts[0][1]];
  const slant: LPath = { id: "bgp:x:by", kind: "bgp", pts: [[mx - 20, my - 30], [mx + 20, my + 30]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, slant], jumps: [...L.jumps, { at: [mx, my], on: "bgp:dns:aa", over: "bgp:x:by", n: [0, -1] }] }), /^the crossing of bgp:dns:aa and bgp:x:by at .* is not at a right angle$/);
  // Lines that may not cross: a pair line across the top line; two lines from Core B.
  const t = path("transit");
  const px = (t.pts[0][0] + 30) as number;
  has(checkLayout({ ...B, paths: [...L.paths, { id: "pair:x", kind: "pair", pts: [[px, t.pts[0][1] - 40], [px, t.pts[0][1] + 12]], ends: [] }] }), /^lines transit and pair:x cross at .*: only a BGP line may cross another/);
  const bb = path("bgp:dns:bb");
  const bx = (bb.pts[0][0] + bb.pts[1][0]) / 2;
  has(checkLayout({ ...B, paths: [...L.paths, { id: "bgp:x:bz", kind: "bgp", pts: [[bx, bb.pts[0][1] - 30], [bx, bb.pts[0][1] + 30]], ends: [] }] }), /^lines bgp:dns:bb and bgp:x:bz cross at .*: only a BGP line may cross another, and of two BGP lines one must be from Core A and the other not$/);
  // A line crossing both diagonals 8 across from their crossing (11 from it along each), and a third line through it.
  const close: LPath = { id: "bgp:x:bw", kind: "bgp", pts: [[j0.at[0] + 8, j0.at[1] - 30], [j0.at[0] + 8, j0.at[1] + 30]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, close] }), /^the crossing of .* is 11 from the crossing at/);
  const three: LPath = { id: "bgp:x:bv", kind: "bgp", pts: [[j0.at[0], j0.at[1] - 30], [j0.at[0], j0.at[1] + 30]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, three] }), /more than two lines cross there/);
  // A jump where nothing crosses.
  has(checkLayout({ ...B, jumps: [...L.jumps, { at: [aa.pts[0][0] + 120, aa.pts[0][1]], on: aa.id, over: "transit", n: [0, -1] }] }), /^a line jump at .* where no two lines cross$/);
});

test("the check finds a line through a box, a touch, lines on top of each other or too close, a line hugging a box, an overlap, a stray label, a line off its box and anything off the canvas", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const B = base(L);
  // A line through a card that is not its end.
  const cb = L.cards.find((c) => c.kind === "core" && c.id === "b")!.box;
  const through: LPath = { id: "bgp:x:bt", kind: "bgp", pts: [[cb.x + cb.w / 2, cb.y + cb.h + 30], [cb.x + cb.w / 2, cb.y + cb.h - 30]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, through] }), /^line bgp:x:bt\[0\] runs through card:core:b/);
  // Two lines that touch end to side, one on top of another, one hugging another 4 apart.
  const ln = L.bgp.find((x) => x.id === "bgp:ims:bb")!.path;
  const [m0, m1] = ln.pts;
  const mx = (m0[0] + m1[0]) / 2;
  const touch: LPath = { id: "bgp:x:bt", kind: "bgp", pts: [[mx, m0[1]], [mx - 60, m0[1] - 60]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, touch] }), /bgp:x:bt.* touch|touch.*bgp:x:bt/);
  const onTop: LPath = { id: "bgp:x:bo", kind: "bgp", pts: [[mx - 30, m0[1]], [mx + 30, m0[1]]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, onTop] }), /run on top of each other/);
  const hug: LPath = { id: "bgp:x:bh", kind: "bgp", pts: [[mx - 30, m0[1] - 4], [mx + 30, m0[1] - 4]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, hug] }), /^lines .* run 4 apart/);
  // A line hugging a card it does not belong to, 4 from its side, and a slanted one 4 from its corner.
  const hb: LPath = { id: "bgp:x:bg", kind: "bgp", pts: [[cb.x + cb.w + 4, cb.y + 60], [cb.x + cb.w + 4, cb.y + 100]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, hb] }), /^line bgp:x:bg\[0\] runs 4 from card:core:b/);
  const k = 2 * Math.SQRT2;
  const sl: LPath = { id: "bgp:x:bs", kind: "bgp", pts: [[cb.x + cb.w + k - 20, cb.y + cb.h + k + 20], [cb.x + cb.w + k + 20, cb.y + cb.h + k - 20]], ends: [] };
  has(checkLayout({ ...B, paths: [...L.paths, sl] }), /^line bgp:x:bs\[0\] runs 4 from card:core:b/);
  // Two labels on top of each other, and a label far from its line.
  const lab = L.bgp[0].ends[0].box;
  has(checkLayout({ ...B, boxes: [...L.boxes, { ...lab, id: "label:twin" }] }), /label:twin.*overlap|overlap.*label:twin/);
  has(checkLayout({ ...B, boxes: L.boxes.map((x) => (x.id === lab.id ? { ...x, x: L.W - x.w - 1, y: L.H - x.h - 1 } : x)) }), new RegExp(`^label ${lab.id} is far from its line$`));
  // A line along the tube, 4 clear of its edge.
  const t = L.paths.find((p) => p.id === "transit")!;
  const ty = t.pts[0][1] + TUBE_W / 2 + 4;
  has(checkLayout({ ...B, paths: [...L.paths, { id: "pair:x", kind: "pair", pts: [[t.pts[0][0] + 300, ty], [t.pts[0][0] + 400, ty]], ends: [] }] }), /^lines transit\[0\] and pair:x\[0\] run 4 apart$/);
  // A BGP line that stops short of its card.
  const p0 = L.bgp[0].path;
  const short = { ...p0, pts: [[p0.pts[0][0] - 5, p0.pts[0][1]], ...p0.pts.slice(1)] as Pt[] };
  has(checkLayout({ ...B, paths: L.paths.map((x) => (x.id === p0.id ? short : x)) }), new RegExp(`^line ${p0.id} does not start on ${p0.ends[0]}$`));
  // Off the canvas.
  has(checkLayout({ ...B, W: L.W - 40 }), /leaves the canvas/);
});

test("the check finds a line without a label at an end or with two there, an end label away from its end, a label over a line jump or a line's end", () => {
  const L = layoutCluster(clusterView(everySession(), NOW));
  const B = base(L);
  const b = L.bgp.find((x) => x.id === "bgp:ims:ab")!;
  const [core, far] = b.ends.map((e) => e.box);
  const pl = L.pairLines.find((p) => p.kind === "core")!.lines[0];
  // A BGP line without its far end's label, a pair line without Node B's, and a line with two at its start.
  has(checkLayout({ ...B, boxes: L.boxes.filter((x) => x.id !== far.id) }), /^line bgp:ims:ab has 0 labels at its end, not one$/);
  has(checkLayout({ ...B, boxes: L.boxes.filter((x) => x.id !== pl.ends[1].box.id) }), new RegExp(`^line ${pl.path.id} has 0 labels at its end, not one$`));
  const twin = { ...core, id: "label:twin", y: core.y - core.h - 20 };
  has(checkLayout({ ...B, boxes: [...L.boxes, twin] }), /^line bgp:ims:ab has 2 labels at its start, not one$/);
  // The core end's label moved to the far end (and the far end's to the core's).
  const swapped = L.boxes.map((x) => (x.id === core.id ? { ...x, end: 1 as const } : x.id === far.id ? { ...x, end: 0 as const } : x));
  has(checkLayout({ ...B, boxes: swapped }), /^label label:bgp:ims:ab:core is not next to the end of bgp:ims:ab$/);
  // A label over a line jump, and one over the end of a line.
  const [j] = L.jumps;
  const over = { id: "label:over", kind: "label" as const, x: j.at[0] - 4, y: j.at[1] + JUMP_R, w: 8, h: 8 };
  has(checkLayout({ ...B, boxes: [...L.boxes, over] }), /^label label:over covers the line jump at/);
  const e0 = b.path.pts[0];
  const onEnd = { id: "label:end", kind: "label" as const, x: e0[0] - 24, y: e0[1] + 2, w: 20, h: 10 };
  has(checkLayout({ ...B, boxes: [...L.boxes, onEnd] }), /^label label:end covers the end of line bgp:ims:ab at/);
});
