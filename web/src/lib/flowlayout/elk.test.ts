// Run: npm --prefix web test   (node --test; Node strips the TS types)
// The ELK adapter: what it hands ELK, and what comes back, laid out by the
// same ELK the page runs in its worker (here the bundled, in-process one).
import { test } from "node:test";
import assert from "node:assert/strict";
import ELK from "elkjs/lib/elk.bundled.js";
import { backEdges, layoutWithElk, sides, toElk, type ElkLike } from "./elk.ts";
import { measure } from "./metrics.ts";
import { portSpan, type Box, type Dir, type LayoutInput, type LayoutResult, type Link, type Pt } from "./geometry.ts";
import { analyze } from "../kamflow/model.ts";
import { overviewGraph } from "../kamflow/overview.ts";
import { routeGraph } from "../kamflow/cfg.ts";
import { ROLES, templateFiles } from "../../../scripts/lib/templates.ts";

const elk = new ELK() as unknown as ElkLike;

const link = (id: string, source: string, target: string, extra: Partial<Link> = {}): Link => ({ id, source, target, ...extra });

test("elk: back edges are the marked ones and those that close a cycle", () => {
  const nodes = ["a", "b", "c", "d"];
  // a → b → c → a closes a cycle; d → d is a self-loop; c → b is marked back.
  const links = [link("ab", "a", "b"), link("bc", "b", "c"), link("ca", "c", "a"), link("cb", "c", "b", { back: true }), link("dd", "d", "d"), link("ad", "a", "d")];
  assert.deepEqual([...backEdges(nodes, links)].sort(), ["ca", "cb"]);
  // Without a cycle nothing is reversed.
  assert.deepEqual([...backEdges(nodes, [link("ab", "a", "b"), link("ac", "a", "c"), link("bc", "b", "c")])], []);
  // The walk starts where nothing points: in d → a → b → d the edge back to d is reversed.
  assert.deepEqual([...backEdges(["a", "b", "d", "e"], [link("ea", "e", "a"), link("ab", "a", "b"), link("bd", "b", "d"), link("da", "d", "a")])], ["da"]);
});

test("elk: every edge end gets a port of its own, on the side facing its layers", () => {
  for (const dir of ["LR", "TB"] as const) {
    const s = sides(dir);
    const input: LayoutInput = {
      dir,
      boxes: ["a", "b", "c"].map((id) => ({ id, width: 100, height: 40 })),
      links: [link("ab", "a", "b", { label: "yes" }), link("ac", "a", "c"), link("ba", "b", "a", { back: true }), link("cc", "c", "c"), link("ax", "a", "missing")],
    };
    const { graph, plan } = toElk(input);
    assert.deepEqual([...plan.reversed], ["ba"]);
    assert.equal(graph.layoutOptions?.["elk.direction"], dir === "LR" ? "RIGHT" : "DOWN");
    assert.equal(graph.layoutOptions?.["elk.edgeRouting"], "ORTHOGONAL");
    const sideOf = new Map<string, string>();
    for (const n of graph.children ?? []) {
      assert.equal(n.layoutOptions?.["elk.portConstraints"], "FIXED_SIDE");
      for (const p of n.ports ?? []) sideOf.set(p.id, `${n.id}:${p.layoutOptions?.["elk.port.side"]}`);
    }
    const e = new Map((graph.edges ?? []).map((x) => [x.id, x]));
    assert.equal(e.size, 4, "the edge to a missing node is left out");
    const ends = [...e.values()].flatMap((x) => [...x.sources, ...x.targets]);
    assert.equal(new Set(ends).size, ends.length, "no two edge ends share a port");
    assert.deepEqual([sideOf.get(e.get("ab")!.sources[0]), sideOf.get(e.get("ab")!.targets[0])], [`a:${s.out}`, `b:${s.in}`]);
    // The back edge is handed over the other way round: out of a's far side into b's near one.
    assert.deepEqual([sideOf.get(e.get("ba")!.sources[0]), sideOf.get(e.get("ba")!.targets[0])], [`a:${s.out}`, `b:${s.in}`]);
    assert.deepEqual([sideOf.get(e.get("cc")!.sources[0]), sideOf.get(e.get("cc")!.targets[0])], [`c:${s.loop}`, `c:${s.loop}`]);
    assert.equal(e.get("ab")!.labels?.[0].text, "yes");
  }
});

/** A small graph with what the flow graphs have: fan-out and fan-in, a loop, a self-loop, a long edge, labels. */
function sample(dir: Dir): LayoutInput {
  const boxes: Box[] = [
    { id: "start", width: 220, height: 60 },
    { id: "if", width: 260, height: 70 },
    { id: "yes", width: 200, height: 90 },
    { id: "no", width: 180, height: 50 },
    { id: "loop", width: 260, height: 70 },
    { id: "body", width: 240, height: 80 },
    { id: "end", width: 150, height: 40 },
  ];
  const links: Link[] = [
    link("e1", "start", "if"),
    link("e2", "if", "yes", { label: "yes" }),
    link("e3", "if", "no", { label: "no" }),
    link("e4", "yes", "loop"),
    link("e5", "no", "end"),
    link("e6", "loop", "body", { label: "each" }),
    link("e7", "body", "loop", { back: true, label: "again" }),
    link("e8", "loop", "end", { label: "done" }),
    link("e9", "start", "end", { label: "exit" }),
    link("e10", "body", "body"),
  ];
  return { boxes, links, dir };
}

/** onSide: which side of its box a point lies on. */
function onSide(input: LayoutInput, res: LayoutResult, id: string, p: Pt): string | undefined {
  const b = input.boxes.find((x) => x.id === id)!;
  const { x, y } = res.nodes[id];
  if (Math.abs(p[0] - x) < 1) return "WEST";
  if (Math.abs(p[0] - x - b.width) < 1) return "EAST";
  if (Math.abs(p[1] - y) < 1) return "NORTH";
  if (Math.abs(p[1] - y - b.height) < 1) return "SOUTH";
  return undefined;
}

test("elk: the drawing is orthogonal, clean, and runs from source to target", async () => {
  for (const dir of ["LR", "TB"] as const) {
    const input = sample(dir);
    const res = await layoutWithElk(elk, input);
    const m = measure(input, res);
    assert.deepEqual(
      { crossings: m.crossings, overlaps: m.overlaps, throughNodes: m.throughNodes, diagonal: m.diagonal, detached: m.detached, labelHits: m.labelHits },
      { crossings: 0, overlaps: 0, throughNodes: 0, diagonal: 0, detached: 0, labelHits: 0 },
      dir,
    );
    const s = sides(dir);
    for (const l of input.links) {
      const pts = res.edges[l.id].points;
      assert.ok(pts.length >= 2, `${dir} ${l.id} has a route`);
      const from = onSide(input, res, l.source, pts[0]);
      const to = onSide(input, res, l.target, pts[pts.length - 1]);
      if (l.source === l.target) assert.deepEqual([from, to], [s.loop, s.loop], `${dir} ${l.id}`);
      else if (l.back) assert.deepEqual([from, to], [s.in, s.out], `${dir} ${l.id}: back edges leave the near side, reach the far one`);
      else assert.deepEqual([from, to], [s.out, s.in], `${dir} ${l.id}`);
    }
    // Each end at a point of its own on the node.
    const ends = new Map<string, string>();
    for (const l of input.links) {
      const pts = res.edges[l.id].points;
      for (const [node, p] of [
        [l.source, pts[0]],
        [l.target, pts[pts.length - 1]],
      ] as const) {
        const k = `${node}@${Math.round(p[0])},${Math.round(p[1])}`;
        assert.ok(!ends.has(k), `${dir}: ${l.id} and ${ends.get(k)} share an anchor on ${node}`);
        ends.set(k, l.id);
      }
    }
    // Labels come back as centres near their edge.
    for (const l of input.links.filter((x) => x.label)) assert.ok(res.edges[l.id].label, `${dir} ${l.id} label placed`);
    // Layers run along the direction.
    const along = (id: string) => (dir === "LR" ? res.nodes[id].x : res.nodes[id].y);
    assert.ok(along("start") < along("if") && along("if") < along("yes") && along("loop") < along("body"), dir);
  }
});

/** templateInput: a template graph as the page hands it to the layout, with plain node sizes. */
function templateInput(nodes: { id: string }[], links: Link[], dir: Dir): LayoutInput {
  const near = new Map<string, number>();
  const far = new Map<string, number>();
  const add = (m: Map<string, number>, id: string) => m.set(id, (m.get(id) ?? 0) + 1);
  const rev = backEdges(
    nodes.map((n) => n.id),
    links,
  );
  for (const l of links) {
    if (l.source === l.target) continue;
    add(rev.has(l.id) ? near : far, l.source);
    add(rev.has(l.id) ? far : near, l.target);
  }
  const boxes = nodes.map((n) => {
    const cross = portSpan(Math.max(near.get(n.id) ?? 0, far.get(n.id) ?? 0));
    return dir === "LR" ? { id: n.id, width: 260, height: Math.max(66, cross) } : { id: n.id, width: Math.max(260, cross), height: 66 };
  });
  return { boxes, links, dir };
}

test("elk: the CSCF templates lay out without overlaps or lines through nodes", async () => {
  const crossings: Record<string, number> = {};
  for (const role of ROLES) {
    const { entry, files } = templateFiles(role);
    const model = analyze({ component: role, entry, files });
    const ov = overviewGraph(model, {});
    const ovLinks = ov.edges.map((e) => link(e.id, e.source, e.target, { label: e.kind === "call" || e.kind === "entry" ? (e.count > 1 ? `×${e.count}` : undefined) : e.label }));
    const graphs: [string, LayoutInput][] = (["LR", "TB"] as const).map((dir) => [`${role} overview ${dir}`, templateInput(ov.nodes, ovLinks, dir)]);
    for (const r of model.byId.values()) {
      if (r.inactive) continue;
      const g = routeGraph(model, r, {});
      graphs.push([`${role} ${r.id} TB`, templateInput(g.nodes, g.edges.map((e) => link(e.id, e.source, e.target, { back: e.kind === "loop", label: e.label })), "TB")]);
    }
    for (const [name, input] of graphs) {
      const m = measure(input, await layoutWithElk(elk, input));
      assert.deepEqual(
        { overlaps: m.overlaps, throughNodes: m.throughNodes, diagonal: m.diagonal, detached: m.detached },
        { overlaps: 0, throughNodes: 0, diagonal: 0, detached: 0 },
        name,
      );
      assert.equal(m.edges, input.links.filter((l) => input.boxes.some((b) => b.id === l.source) && input.boxes.some((b) => b.id === l.target)).length, `${name}: every edge drawn`);
      if (name.includes("overview")) crossings[name] = m.crossings;
    }
  }
  // dagre with the old router crossed 420 times on the P-CSCF overview, 24 on the S-CSCF's and 17 on the TAS's
  // (before voicemail; route VOICEMAIL, called from the request and failure routes, took the TAS's from at most 8 to 15).
  assert.ok(crossings["pcscf overview LR"] < 200 && crossings["pcscf overview TB"] < 200, JSON.stringify(crossings));
  // The S-CSCF's went from 6 to 8 with route GW_CONTACT, called from the request route and from pstn_reply.
  assert.ok(crossings["scscf overview LR"] <= 8 && crossings["tas overview LR"] <= 16 && crossings["icscf overview LR"] === 0, JSON.stringify(crossings));
});
