// The sections of the pages that have a second navbar (components/layout/SectionLayout.tsx): one list in
// nav.shared.json, read here by the pages and by internal/api/ui_nav.go for GET /ui/nav, so the navbar and
// EasyManager's tree list the same sections under the same names. sectionpages.test.ts fails on drift.
import navShared from "./nav.shared.json" with { type: "json" };
import type { SectionItem } from "./sectionnav.ts";

interface PageSections {
  key: string;
  default: string;
  items: { id: string; label: string }[];
}

const pages: Record<string, PageSections> = {};
for (const s of navShared.sections) {
  for (const i of s.items as { path: string; sections?: PageSections }[]) if (i.sections) pages[i.path] = i.sections;
}

/** pageSections: the page's sections as navbar items (hidden, badges and tones are the page's to add). */
export function pageSections<T extends string = string>(path: string): SectionItem<T>[] {
  const p = pages[path];
  if (!p) throw new Error(`nav.shared.json lists no sections for ${path}`);
  return p.items.map((i) => ({ id: i.id as T, label: i.label }));
}

/** pageDefault: the section the page opens on (no ?<key> in its address). */
export function pageDefault<T extends string = string>(path: string): T {
  const p = pages[path];
  if (!p) throw new Error(`nav.shared.json lists no sections for ${path}`);
  return p.default as T;
}

/** pageKey: the search key the page keeps its section in. */
export function pageKey(path: string): string {
  const p = pages[path];
  if (!p) throw new Error(`nav.shared.json lists no sections for ${path}`);
  return p.key;
}

/** sectionPaths: every page that has sections. */
export const sectionPaths = Object.keys(pages);
