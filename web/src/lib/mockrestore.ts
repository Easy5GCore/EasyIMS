// Mock restore (Backups, Restore a full backup): what a restore would change,
// item by item. The list rules live here, pure, so they are tested without a
// browser.

import type { components } from "../api/schema";

export type MockItem = components["schemas"]["MockItem"];
export type MockItemDiff = components["schemas"]["MockItemDiff"];

export type MockTone = "neutral" | "ok" | "warn" | "err" | "info" | "accent";

/** Statuses a restore acts on; the table shows only these until "Show All". */
const ACTIVE = new Set(["changed", "added", "removed"]);

/** Chip colour: green is new, red is going away, amber is changed, as the diff editor uses them. */
export function statusTone(status: string): MockTone {
  switch (status) {
    case "added":
      return "ok";
    case "removed":
      return "err";
    case "changed":
      return "warn";
    case "kept":
      return "info";
    default:
      return "neutral";
  }
}

export function statusLabel(status: string): string {
  return status.charAt(0).toUpperCase() + status.slice(1);
}

/** The items to list: the ones a restore changes, or all of them. */
export function visibleItems(items: MockItem[], showAll: boolean): MockItem[] {
  return showAll ? items : items.filter((i) => ACTIVE.has(i.status));
}

/** How many items each status has, for the header. */
export function statusCounts(items: MockItem[]): Record<string, number> {
  const out: Record<string, number> = {
    changed: 0,
    added: 0,
    removed: 0,
    kept: 0,
    unchanged: 0,
  };
  for (const i of items) out[i.status] = (out[i.status] ?? 0) + 1;
  return out;
}

/** The line above the table: "3 changed, 1 added, 12 unchanged". */
export function countsLine(items: MockItem[]): string {
  const c = statusCounts(items);
  const parts = ["changed", "added", "removed", "kept", "unchanged"]
    .filter((s) => c[s] > 0)
    .map((s) => `${c[s]} ${s}`);
  return parts.length ? parts.join(", ") : "nothing to compare";
}

/** The notices under the diff: masked and cut text, and the item's own note. */
export function diffNotices(d: MockItemDiff): string[] {
  const out: string[] = [];
  if (d.masked)
    out.push(
      "Secrets are masked: «secret xxxxxxxx» is a fingerprint, equal on both sides when the secret is equal.",
    );
  if (d.truncated) out.push("Cut at 1 MiB per side: the rest is not shown.");
  if (d.note && !out.some((n) => d.note.includes(n))) out.push(d.note);
  return out;
}

/** The item's id as one URL path segment (ids hold slashes and colons). */
export function itemPathId(id: string): string {
  return encodeURIComponent(id);
}
