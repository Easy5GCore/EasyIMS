// The "Managed by EasyManager" surfaces: the banner on owned pages and the
// read-only gate that turns the page's forms off for a person who did not
// come through EasyManager.
import { useEffect, useRef, type ReactNode } from "react";
import { Link, useRouterState } from "@tanstack/react-router";
import { ExternalLink } from "lucide-react";
import { Button, Callout } from "@/components/ui";
import { SectionBannerContext, useSectionBannerSlot } from "@/components/layout/SectionLayout";
import { useMe } from "@/lib/auth";
import { appPath, embed } from "@/lib/env";
import { isReadOnlyPage, locked, managerUrl, showsBanner } from "@/lib/owner";
import { useOwner } from "./useOwner";

/** useManagedState says whether the current page is owned for this person and why. */
export function useManagedState() {
  const { data: me } = useMe();
  const st = useOwner().data;
  const path = appPath(useRouterState({ select: (s) => s.location.pathname }));
  const isLocked = !embed && locked(st, me?.via_owner);
  return { st, path, banner: isLocked && showsBanner(path), readOnly: isLocked && isReadOnlyPage(path) };
}

/** ManagedBanner tops an owned page: the node is managed by EasyManager, with a button that opens it. */
export function ManagedBanner() {
  const { st, banner, readOnly } = useManagedState();
  if (!banner || !st?.owner) return null;
  const url = managerUrl(st.owner);
  return (
    <div className="px-4 pt-4 sm:px-6 lg:px-8" data-keep-enabled>
      <Callout tone="accent" title={`Managed by EasyManager: ${st.owner.name}`}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p>
            {readOnly
              ? "This page is read-only here. Make changes in EasyManager (or release this node from Administration, Owner)."
              : "Its configuration is changed in EasyManager: a change made here is refused. Tools and subscribers stay here."}
          </p>
          <div className="flex items-center gap-2">
            <Link to="/owner" className="text-sm text-accent hover:underline">
              The owner
            </Link>
            {url && (
              <a href={url} target="_blank" rel="noopener noreferrer">
                <Button size="sm" variant="primary">
                  <ExternalLink className="size-3.5" /> Open EasyManager
                </Button>
              </a>
            )}
          </div>
        </div>
      </Callout>
    </div>
  );
}

const keepEnabled = "[role=tab],[role=tablist] *,[role=radio],[role=radiogroup] *,[aria-expanded],[data-keep-enabled],[data-keep-enabled] *";

/** ReadOnlyGate turns the controls of an owned page off (inputs, selects and
 * buttons), except navigation inside the page (tabs, switches between views,
 * folds). The 409 of the API stays the real guard; this is the plain way to
 * see the page without trying to change it. */
export function ReadOnlyGate({ children }: { children: ReactNode }) {
  const { readOnly } = useManagedState();
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = ref.current;
    if (!el || !readOnly) return;
    const off = new Set<Element>();
    const apply = () => {
      el.querySelectorAll("input, select, textarea, button").forEach((c) => {
        if (c.matches(keepEnabled) || (c as HTMLInputElement).disabled) return;
        (c as HTMLInputElement).disabled = true;
        c.setAttribute("data-owned-off", "");
        off.add(c);
      });
    };
    apply();
    const mo = new MutationObserver(apply);
    mo.observe(el, { childList: true, subtree: true });
    return () => {
      mo.disconnect();
      off.forEach((c) => {
        (c as HTMLInputElement).disabled = false;
        c.removeAttribute("data-owned-off");
      });
    };
  }, [readOnly]);
  return (
    <div ref={ref} className="contents" data-read-only={readOnly || undefined}>
      {children}
    </div>
  );
}

/** OwnedPage is the shell's page frame: the banner and the read-only gate. A page with a section navbar shows the
 * banner at the top of its right column, so the navbar runs the full height. */
export function OwnedPage({ children }: { children: ReactNode }) {
  const slot = useSectionBannerSlot(<ManagedBanner />);
  return (
    <SectionBannerContext.Provider value={slot.value}>
      {slot.shellShows && slot.value.node}
      <ReadOnlyGate>{children}</ReadOnlyGate>
    </SectionBannerContext.Provider>
  );
}
