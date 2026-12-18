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
  todo: { add: number; update: number; remove: number };
}

/** poolSummary says whether the host's routes are in step with the core. */
export function poolSummary(p: { needed: boolean; changes: PoolChange[] }): PoolSummary {
  const todo = { add: 0, update: 0, remove: 0 };
  for (const c of p.changes) {
    if (c.action === "add") todo.add++;
    else if (c.action === "update") todo.update++;
    else if (c.action === "remove") todo.remove++;
  }
  if (!p.needed) return { tone: "neutral", label: "Learned over BGP", todo };
  if (todo.add + todo.update + todo.remove === 0) return { tone: "ok", label: "In step with the core", todo };
  return { tone: "warn", label: "Out of step with the core", todo };
}

/** todoText is the button's label: "Update routes (2 to add, 1 to remove)". */
export function todoText(t: PoolSummary["todo"]): string {
  const parts: string[] = [];
  if (t.add) parts.push(`${t.add} to add`);
  if (t.update) parts.push(`${t.update} to change`);
  if (t.remove) parts.push(`${t.remove} to remove`);
  return parts.length ? `Update routes (${parts.join(", ")})` : "Update routes";
}
