// Shapes and sizes shared by the flow layout (elk.ts, which hands the graph
// to ELK in a worker), the page (components/flow) and the layout figures
// (metrics.ts), kept apart so the page doesn't load ELK.

export type Dir = "TB" | "LR";

export interface Box {
  id: string;
  width: number;
  height: number;
}

export interface Link {
  id: string;
  source: string;
  target: string;
  /** A loop edge, running back against the flow (the layout hands it to ELK reversed). */
  back?: boolean;
  label?: string;
}

export interface LayoutInput {
  boxes: Box[];
  links: Link[];
  dir: Dir;
}

export type Pt = [number, number];

export interface LayoutResult {
  /** Top-left corner of every node. */
  nodes: Record<string, { x: number; y: number }>;
  /** Every edge's corner points from source to target, and its label's centre. */
  edges: Record<string, { points: Pt[]; label?: Pt }>;
  ms: number;
}

/** Distance between two ports on a node side, and from a port to the corner. */
export const PORT_GAP = 12;
export const PORT_PAD = 14;

/** The side length a node needs for n ports. */
export const portSpan = (n: number) => (n <= 1 ? 0 : 2 * PORT_PAD + (n - 1) * PORT_GAP);

/** The width the canvas gives an edge label (FlowEdge renders it at 10.5px). */
export const labelWidth = (label: string) => Math.min(160, label.length * 6.6 + 18);

/** The height the canvas gives an edge label. */
export const LABEL_H = 18;
