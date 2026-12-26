// PageDrafts: the page's bottom bar for a page made of several forms that
// each save on their own (the System page's Host and Backup & restore
// tabs). Each form registers with useDraftSection; the bar shows what is
// unsaved, Discard and Save (which saves every changed form in turn), and
// leaving the page with unsaved changes asks first.
import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { useBlocker } from "@tanstack/react-router";
import { toast } from "sonner";
import { Save, Undo2 } from "lucide-react";
import { errorMessage } from "@/lib/api";
import { Badge, Button, Confirm, Dot, PageActionBar } from "@/components/ui";

/** One form on the page whose changes the bottom bar saves. */
export interface DraftSection {
  /** Its name in the bar and in messages, as on its card ("Settings"). */
  title: string;
  /** It differs from what is saved. */
  dirty: boolean;
  /** Why it can't be saved as it is: shown in the bar, and Save waits. */
  problem?: string;
  /** A save is running. */
  saving: boolean;
  /** Saves it; rejects when that fails (the form shows the error too). */
  save: () => Promise<unknown>;
  /** Puts back what is saved. */
  discard: () => void;
}

type Register = (id: string, s: DraftSection | undefined) => void;
const Ctx = createContext<Register | null>(null);

/**
 * useDraftSection puts a form in the page's bottom bar (undefined while it
 * is loading). Outside PageDrafts it does nothing.
 */
export function useDraftSection(id: string, s: DraftSection | undefined) {
  const register = useContext(Ctx);
  const latest = useRef(s);
  useEffect(() => {
    latest.current = s;
  });
  const on = !!s;
  const title = s?.title ?? "";
  const dirty = !!s?.dirty;
  const problem = s?.problem;
  const saving = !!s?.saving;
  useEffect(() => {
    if (!register) return;
    register(
      id,
      on
        ? {
            title,
            dirty,
            problem,
            saving,
            save: () => latest.current?.save() ?? Promise.resolve(),
            discard: () => latest.current?.discard(),
          }
        : undefined,
    );
  }, [register, id, on, title, dirty, problem, saving]);
  useEffect(() => () => register?.(id, undefined), [register, id]);
}

/** PageDrafts renders its forms, then the page's bottom bar for them. */
export function PageDrafts({ writable, children }: { writable: boolean; children: ReactNode }) {
  const [sections, setSections] = useState<Record<string, DraftSection>>({});
  const register = useCallback<Register>(
    (id, s) =>
      setSections((prev) => {
        if (s) return { ...prev, [id]: s };
        if (!(id in prev)) return prev;
        const next = { ...prev };
        delete next[id];
        return next;
      }),
    [],
  );
  const [busy, setBusy] = useState(false);
  const all = Object.values(sections);
  const changed = all.filter((s) => s.dirty);
  const names = changed.map((s) => s.title).join(", ");
  const problem = changed.find((s) => s.problem);
  const saving = busy || all.some((s) => s.saving);
  const blocker = useBlocker({
    shouldBlockFn: () => changed.length > 0,
    enableBeforeUnload: () => changed.length > 0,
    disabled: changed.length === 0,
    withResolver: true,
  });
  const saveAll = async () => {
    setBusy(true);
    const done: string[] = [];
    try {
      for (const s of changed) {
        try {
          await s.save();
          done.push(s.title);
        } catch (e) {
          toast.error(`${s.title} not saved: ${errorMessage(e)}`);
          return;
        }
      }
      toast.success(`Saved: ${done.join(", ")}`);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Ctx.Provider value={register}>
      {children}
      {all.length > 0 && (
        <PageActionBar>
          {!writable && <Badge>read-only</Badge>}
          {changed.length > 0 && (
            <Badge tone="warn">
              <Dot tone="warn" /> unsaved changes: {names}
            </Badge>
          )}
          {problem && (
            <span className="text-xs text-fg-muted">
              {problem.title}: {problem.problem}
            </span>
          )}
          {writable && changed.length > 0 && (
            <Button variant="ghost" size="sm" onClick={() => changed.forEach((s) => s.discard())} disabled={saving}>
              <Undo2 className="size-3.5" /> Discard
            </Button>
          )}
          {writable && (
            <Button
              variant="primary"
              size="sm"
              disabled={changed.length === 0 || !!problem}
              loading={saving}
              onClick={() => void saveAll()}
            >
              <Save className="size-3.5" /> Save
            </Button>
          )}
        </PageActionBar>
      )}
      <Confirm
        open={blocker.status === "blocked"}
        onOpenChange={(v) => !v && blocker.reset?.()}
        title="Leave without saving?"
        confirmLabel="Discard changes"
        danger
        onConfirm={() => blocker.proceed?.()}
      >
        Your changes ({names}) are not saved and will be lost.
      </Confirm>
    </Ctx.Provider>
  );
}
