// Run: npm --prefix web test   (node --test; Node strips the TS types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { measure } from "./metrics.ts";
import type { LayoutInput, LayoutResult, Pt } from "./geometry.ts";

/** A layout of four 40×20 boxes in the corners of a 200×200 square, with the given edges. */
function square(edges: Record<string, { s: string; t: string; points: Pt[]; label?: string; at?: Pt }>): [LayoutInput, LayoutResult] {
  const boxes = ["a", "b", "c", "d"].map((id) => ({ id, width: 40, height: 20 }));
  const nodes = { a: { x: 0, y: 0 }, b: { x: 160, y: 0 }, c: { x: 0, y: 180 }, d: { x: 160, y: 180 } };
  const links = Object.entries(edges).map(([id, e]) => ({ id, source: e.s, target: e.t, label: e.label }));
  const res: LayoutResult = { nodes, edges: {}, ms: 0 };
  for (const [id, e] of Object.entries(edges)) res.edges[id] = { points: e.points, label: e.at };
  return [{ boxes, links, dir: "TB" }, res];
}

test("metrics: two edges crossing once", () => {
  const m = measure(
    ...square({
      // a (bottom) down, across to the right, down into d's top
      ad: { s: "a", t: "d", points: [[20, 20], [20, 100], [180, 100], [180, 180]] },
      // b (bottom) down, across to the left, down into c's top
      bc: { s: "b", t: "c", points: [[180, 20], [180, 60], [30, 60], [30, 180]] },
    }),
  );
  // bc's vertical at x=30 (60→180) crosses ad's horizontal at y=100 (20→180).
  // ad's vertical at x=180 (100→180) doesn't reach bc's horizontal at y=60.
  assert.equal(m.crossings, 1);
  assert.equal(m.overlaps, 0);
  assert.equal(m.throughNodes, 0);
  assert.equal(m.detached, 0);
  assert.equal(m.bends, 4);
});

test("metrics: a crossing on a point between two pieces of a line counts once", () => {
  const m = measure(
    ...square({
      ad: { s: "a", t: "d", points: [[20, 20], [20, 100], [170, 100], [170, 180]] },
      // runs down x=100 through ad's horizontal, split in two right where it crosses
      bc: { s: "b", t: "c", points: [[170, 20], [170, 40], [100, 40], [100, 100], [100, 140], [20, 140], [20, 180]] },
    }),
  );
  assert.equal(m.crossings, 1);
});

test("metrics: edges that only meet at a shared node don't cross", () => {
  const m = measure(
    ...square({
      ab: { s: "a", t: "b", points: [[40, 10], [160, 10]] },
      ac: { s: "a", t: "c", points: [[20, 20], [20, 180]] },
      ad: { s: "a", t: "d", points: [[30, 20], [30, 100], [180, 100], [180, 180]] },
    }),
  );
  assert.equal(m.crossings, 0);
});

test("metrics: shared and stacked stretches are overlaps", () => {
  const m = measure(
    ...square({
      ad: { s: "a", t: "d", points: [[20, 20], [20, 100], [180, 100], [180, 180]] },
      // runs along y=101 between x=60 and 150: on top of ad's leg
      bd: { s: "b", t: "d", points: [[170, 20], [170, 60], [60, 60], [60, 101], [150, 101], [150, 180]] },
    }),
  );
  assert.equal(m.overlaps, 1);
  const apart = measure(
    ...square({
      ad: { s: "a", t: "d", points: [[20, 20], [20, 100], [180, 100], [180, 180]] },
      bd: { s: "b", t: "d", points: [[170, 20], [170, 60], [60, 60], [60, 112], [150, 112], [150, 180]] },
    }),
  );
  assert.equal(apart.overlaps, 0);
});

test("metrics: lines through nodes, diagonals, loose ends and labels on nodes", () => {
  const m = measure(
    ...square({
      // down from a into c and on through it to d: two pieces inside c
      // (a's box is 0..40 × 0..20, c's 0..40 × 180..200)
      ad: { s: "a", t: "d", points: [[20, 20], [20, 190], [160, 190]] },
      // a diagonal that ends short of d
      bd: { s: "b", t: "d", points: [[180, 20], [170, 150]], label: "yes", at: [20, 10] },
    }),
  );
  assert.equal(m.throughNodes, 2);
  assert.equal(m.diagonal, 1);
  assert.equal(m.detached, 1);
  assert.ok(m.labelHits >= 1, "the label sits on node a");
});
