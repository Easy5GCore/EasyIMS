// A page's sections in a second vertical navbar next to the main one (lib/sectionnav.ts says why and how). Shared
// byte-identical by EasyOpen5GS, EasyIMS and EasyDNS: change the three repos together.
//
// Use it at the root of a page that has sections: the navbar on the left, the page (its header, the section's content
// and its bottom action bar) on the right, scrolling on its own. It shows the same way when EasyManager frames the page.
// The shell's page banner (EasyManager's "Managed by" note) moves into the right column, so the navbar runs the full
// height; the navbar is page navigation, so a read-only fence on an owned page leaves it working.
import { createContext, useCallback, useContext, useLayoutEffect, useMemo, useState, type ReactNode } from "react";
import { SideNav, SideNavLabel } from "@/components/layout/SidePanel";
import { groupSections, sectionToneClass, visibleSections, type SectionItem } from "@/lib/sectionnav";

/** The shell's page banner, handed to a page with a section navbar: the page shows it at the top of its right column. */
export interface SectionBanner {
  node: ReactNode;
  /** A section navbar on the page takes the banner over; the returned function gives it back. */
  claim: () => () => void;
}

export const SectionBannerContext = createContext<SectionBanner | null>(null);

/** useSectionBannerSlot is the shell's side: provide value through SectionBannerContext, and show node yourself only
 * while shellShows (no section navbar on the page took it over). */
export function useSectionBannerSlot(node: ReactNode): { value: SectionBanner; shellShows: boolean } {
  const [claims, setClaims] = useState(0);
  const claim = useCallback(() => {
    setClaims((n) => n + 1);
    return () => setClaims((n) => n - 1);
  }, []);
  const value = useMemo(() => ({ node, claim }), [node, claim]);
  return { value, shellShows: claims === 0 };
}

export interface SectionLayoutProps<T extends string> {
  /** Remembers the navbar's width and collapsed state (the side navbar's id: section.<id>). */
  id: string;
  /** The navbar's title: the page's name. */
  title: string;
  sections: SectionItem<T>[];
  /** The section shown (from the URL, through pickSection). */
  current: T;
  /** Moves to a section: the page writes it into the URL. */
  onSelect: (id: T) => void;
  children: ReactNode;
}

export function SectionLayout<T extends string>({ id, title, sections, current, onSelect, children }: SectionLayoutProps<T>) {
  const banner = useContext(SectionBannerContext);
  const claim = banner?.claim;
  useLayoutEffect(() => claim?.(), [claim]);
  const shown = visibleSections(sections);
  return (
    <div className="flex h-full min-h-0" data-section-layout={id}>
      <SideNav id={`section.${id}`} title={title} count={shown.length} label={`${title} sections`} className="border-r border-line bg-surface-2/40">
        <nav aria-label={`${title} sections`} data-owned-allow data-keep-enabled>
          <ul className="space-y-0.5 p-1.5">
            {groupSections(shown).map((g, gi) => (
              <li key={`${g.group}:${gi}`} className="pt-2 first:pt-0">
                {g.group !== "" && <p className="label-caps px-2 pb-1">{g.group}</p>}
                <ul className="space-y-0.5">
                  {g.items.map((s) => {
                    const on = s.id === current;
                    return (
                      <li key={s.id}>
                        <button
                          type="button"
                          onClick={() => onSelect(s.id)}
                          aria-current={on ? "page" : undefined}
                          data-section={s.id}
                          className={`flex w-full items-center gap-2 rounded-md border px-2 py-1.5 text-left text-[13px] ${on ? "border-accent/40 bg-accent-soft" : "border-transparent hover:bg-surface-3"}`}
                        >
                          <SideNavLabel name={s.label} />
                          {s.badge !== undefined && s.badge !== "" && (
                            <span className={`ml-auto shrink-0 text-[11px] tabular-nums ${sectionToneClass(s.tone)}`}>{s.badge}</span>
                          )}
                        </button>
                      </li>
                    );
                  })}
                </ul>
              </li>
            ))}
          </ul>
        </nav>
      </SideNav>
      <div className="min-w-0 flex-1 overflow-y-auto">
        {banner?.node}
        {children}
      </div>
    </div>
  );
}
