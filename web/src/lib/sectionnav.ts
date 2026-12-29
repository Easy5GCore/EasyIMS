// Section navigation: a page's sections (what used to be a row of tabs across the top of a settings page) in a second
// vertical navbar next to the main one, the way EasyManager lists a product's pages in a second navbar next to its
// own sidebar. Owner rule 2026-12-29: the nodes (EasyOpen5GS, EasyIMS, EasyDNS) look like EasyManager: no settings
// page with a horizontal bar of tabs at the top. EasyManager itself stays as it is.
//
// Shared byte-identical by EasyOpen5GS, EasyIMS and EasyDNS: web/src/lib/sectionnav.ts, web/src/lib/sectionnav.test.ts
// and web/src/components/layout/SectionLayout.tsx. Change the three repos together.
//
// The section lives in the URL (?tab=<id>, or the key the page already uses), so a link, a reload and the docs reach
// it. The navbar shows the same way when EasyManager frames the page: EasyManager's tree lists the pages, the page's
// own navbar its sections.

export type SectionTone = "ok" | "warn" | "err" | "info" | "neutral";

export interface SectionItem<T extends string = string> {
  id: T;
  label: string;
  /** A heading the item sits under; consecutive items with the same group share one heading. */
  group?: string;
  /** Not offered (no permission, feature off): left out, and a URL naming it falls back. */
  hidden?: boolean;
  /** A short count or state beside the label ("3", "Off"). */
  badge?: string | number;
  /** The badge's tone (neutral when absent). */
  tone?: SectionTone;
}

export interface SectionGroup<T extends string = string> {
  /** The heading ("" for items without a group). */
  group: string;
  items: SectionItem<T>[];
}

/** visibleSections: the offered sections, in order. */
export function visibleSections<T extends string>(items: SectionItem<T>[]): SectionItem<T>[] {
  return items.filter((i) => !i.hidden);
}

/** groupSections: the offered sections in runs under the same heading, in order. A group that comes back after
 * another one starts a new heading, so the navbar always shows the page's own order. */
export function groupSections<T extends string>(items: SectionItem<T>[]): SectionGroup<T>[] {
  const out: SectionGroup<T>[] = [];
  for (const i of visibleSections(items)) {
    const g = i.group ?? "";
    const last = out[out.length - 1];
    if (last && last.group === g) last.items.push(i);
    else out.push({ group: g, items: [i] });
  }
  return out;
}

/** pickSection: the wanted section when it is offered, else the fallback when it is offered, else the first offered
 * one (undefined when none is). */
export function pickSection<T extends string>(items: SectionItem<T>[], wanted: string | null | undefined, fallback?: T): T | undefined {
  const shown = visibleSections(items);
  const hit = shown.find((i) => i.id === wanted);
  if (hit) return hit.id;
  if (fallback !== undefined && shown.some((i) => i.id === fallback)) return fallback;
  return shown[0]?.id;
}

/** sectionToneClass: the text colour of a badge tone. */
export function sectionToneClass(t: SectionTone | undefined): string {
  switch (t) {
    case "ok":
      return "text-ok";
    case "warn":
      return "text-warn";
    case "err":
      return "text-err";
    case "info":
      return "text-info";
    default:
      return "text-fg-subtle";
  }
}
