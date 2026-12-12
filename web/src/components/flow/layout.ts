// Layered layout (dagre) for the flow graphs. Node sizes are fixed per kind
// so the layout matches what the node components render.
import dagre from "@dagrejs/dagre";

export interface Box {
  id: string;
  width: number;
  height: number;
}

export interface Link {
  source: string;
  target: string;
  /** Back edges (loops) shouldn't push ranks apart. */
  back?: boolean;
  label?: string;
}

export interface Placed {
  x: number;
  y: number;
}

export function layout(boxes: Box[], links: Link[], dir: "TB" | "LR"): Map<string, Placed> {
  const g = new dagre.graphlib.Graph({ multigraph: true });
  g.setGraph({
    rankdir: dir,
    nodesep: dir === "TB" ? 36 : 22,
    ranksep: dir === "TB" ? 46 : 90,
    edgesep: 14,
    marginx: 24,
    marginy: 24,
    ranker: "network-simplex",
  });
  g.setDefaultEdgeLabel(() => ({}));
  for (const b of boxes) g.setNode(b.id, { width: b.width, height: b.height });
  links.forEach((l, i) => {
    if (!g.hasNode(l.source) || !g.hasNode(l.target)) return;
    g.setEdge(l.source, l.target, { weight: l.back ? 0 : 1, minlen: l.back ? 0 : 1, width: l.label ? Math.min(140, l.label.length * 6.5 + 16) : 0, height: l.label ? 18 : 0, labelpos: "c" }, `e${i}`);
  });
  dagre.layout(g);
  const out = new Map<string, Placed>();
  for (const b of boxes) {
    const n = g.node(b.id) as { x: number; y: number } | undefined;
    if (n) out.set(b.id, { x: n.x - b.width / 2, y: n.y - b.height / 2 });
  }
  return out;
}
