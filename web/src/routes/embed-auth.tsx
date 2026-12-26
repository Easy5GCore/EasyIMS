import { useEffect } from "react";
import { Spinner } from "@/components/ui";
import { postToParent } from "@/lib/embed";

/** Shown inside EasyManager's console while the person has no session here:
 * EasyManager is told (a message to the parent) and signs them in. */
export function EmbedAuthPage() {
  useEffect(() => {
    postToParent({ type: "auth" });
    // The parent reloads this frame once the session exists; ask again in case it missed the first.
    const t = window.setInterval(() => postToParent({ type: "auth" }), 5000);
    return () => window.clearInterval(t);
  }, []);
  return (
    <div className="grid h-full place-items-center p-8 text-center">
      <div>
        <Spinner />
        <p className="mt-3 text-sm text-fg-muted">Signing in through EasyManager…</p>
      </div>
    </div>
  );
}
