// A page's current section from the URL (lib/sectionnav.ts says why): the section lives in ?<key>= (tab unless the
// page already used another key), the default section has no key at all, and selecting moves within the same route
// keeping every other search key.
import { useNavigate, useSearch } from "@tanstack/react-router";
import { pickSection, type SectionItem } from "@/lib/sectionnav";
import { pageDefault, pageKey } from "@/lib/sectionpages";

export function useSection<T extends string>(
  path: string,
  items: SectionItem<T>[],
): [T, (id: T, opts?: { replace?: boolean }) => void] {
  const fallback = pageDefault<T>(path);
  const key = pageKey(path);
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const navigate = useNavigate();
  const wanted = typeof search[key] === "string" ? (search[key] as string) : undefined;
  const current = pickSection(items, wanted, fallback) ?? fallback;
  const select = (id: T, opts?: { replace?: boolean }) => {
    void navigate({
      replace: opts?.replace,
      search: ((prev: Record<string, unknown>) => {
        const n = { ...prev };
        if (id === fallback) delete n[key];
        else n[key] = id;
        return n;
      }) as never,
    });
  };
  return [current, select];
}
