// The packet core page's "Core UE pool routes" card: the words for the
// proposal the server works out (GET /packet-core/pool-routes).

export interface PoolChange {
  pool: string;
  action: "add" | "ok" | "update" | "remove";
}

export interface PoolSummary {
  tone: "ok" | "warn" | "neutral";
  label: string;
  /** What the one-click update will do. */
  todo: { add: number; update: number; remove: number; peers: number };
}

export interface PeerLine {
  action: "add" | "ok" | "manual";
}

/** poolSummary says whether the host's routes are in step with the core. */
export function poolSummary(p: {
  needed: boolean;
  changes: PoolChange[];
  peers?: PeerLine[];
}): PoolSummary {
  const todo = { add: 0, update: 0, remove: 0, peers: 0 };
  let manual = 0;
  for (const n of p.peers ?? []) {
    if (n.action === "add") todo.peers++;
    else if (n.action === "manual") manual++;
  }
  for (const c of p.changes) {
    if (c.action === "add") todo.add++;
    else if (c.action === "update") todo.update++;
    else if (c.action === "remove") todo.remove++;
  }
  const count = todo.add + todo.update + todo.remove + todo.peers;
  if (!p.needed && p.changes.length === 0 && (p.peers ?? []).length === 0) return { tone: "neutral", label: "Learned over BGP", todo };
  if (count === 0 && manual === 0) return { tone: "ok", label: "In step with the core", todo };
  return { tone: "warn", label: "Out of step with the core", todo };
}

/** todoText is the button's label: "Update routes (2 to add, 1 to remove)"; with BGP neighbors: "Update (1 neighbor to add, 3 to change)". */
export function todoText(t: PoolSummary["todo"]): string {
  const parts: string[] = [];
  if (t.peers) {
    parts.push(`${t.peers} neighbor${t.peers === 1 ? "" : "s"} to add`);
    if (t.add) parts.push(`${t.add} route${t.add === 1 ? "" : "s"} to add`);
    if (t.update) parts.push(`${t.update} to change`);
    if (t.remove) parts.push(`${t.remove} to remove`);
    return `Update (${parts.join(", ")})`;
  }
  if (t.add) parts.push(`${t.add} to add`);
  if (t.update) parts.push(`${t.update} to change`);
  if (t.remove) parts.push(`${t.remove} to remove`);
  return parts.length ? `Update routes (${parts.join(", ")})` : "Update routes";
}

/** peerText is the neighbor action's badge text. */
export const peerText: Record<PeerLine["action"], string> = {
  ok: "Configured",
  add: "To add",
  manual: "Add by hand",
};

/** resolvedPools lists the pools whose proposed route resolves its gateway through routing. */
export function resolvedPools(
  routes: { destination: string; recursive?: boolean }[] | undefined,
): Set<string> {
  return new Set((routes ?? []).filter((r) => r.recursive).map((r) => r.destination));
}
