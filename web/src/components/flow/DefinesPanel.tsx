// Every preprocessor define the component's scripts set or test: whether it
// is on, where it's written, what it does and which site setting controls it.
import { useMemo, useState } from "react";
import { Search, X } from "lucide-react";
import { Segmented } from "@/components/ui";
import { cn } from "@/lib/utils";
import type { DefineInfo } from "@/lib/kamflow/preproc";
import { defineDoc } from "@/lib/kamflow/kb";
import { Md, Missing } from "./Explain";
import { PanelCollapseButton } from "@/components/layout/SidePanel";

type Filter = "all" | "on" | "off";

/** maskValue hides credentials in define values (DB URLs and the like). */
export function maskValue(name: string, v?: string) {
  if (!v) return v;
  if (/PASS|SECRET|TOKEN|KEY\b/i.test(name)) return "••••••";
  return v.replace(/(:\/\/[^:/@\s"]+:)[^@\s"]+@/g, "$1••••••@");
}

type DefinesPanelProps = { defines: DefineInfo[]; onOpen: (file: string, line: number) => void; onClose: () => void };

/** DefinesPanel: the flow view's defines list; FlowView frames it in a SidePanel. */
export function DefinesPanel(p: DefinesPanelProps) {
  return <DefinesList {...p} />;
}

function DefinesList({ defines, onOpen, onClose }: DefinesPanelProps) {
  const [filter, setFilter] = useState<Filter>("all");
  const [q, setQ] = useState("");
  // Feature switches first: tested by #!ifdef or documented; plain constants after.
  const rows = useMemo(() => {
    const ql = q.trim().toLowerCase();
    return defines
      .filter((d) => d.kind !== "subst")
      .filter((d) => (filter === "on" ? d.active : filter === "off" ? !d.active : true))
      .filter((d) => !ql || d.name.toLowerCase().includes(ql) || defineDoc(d.name)?.summary.toLowerCase().includes(ql))
      .sort((a, b) => {
        const fa = a.usedAt.length || defineDoc(a.name) ? 0 : 1;
        const fb = b.usedAt.length || defineDoc(b.name) ? 0 : 1;
        return fa - fb || a.name.localeCompare(b.name);
      });
  }, [defines, filter, q]);
  const on = defines.filter((d) => d.active && d.kind !== "subst").length;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex items-start gap-2 border-b border-line px-4 py-3">
        <div className="min-w-0 flex-1">
          <h3 className="text-[14px] font-semibold">Defines</h3>
          <p className="mt-0.5 text-[12px] leading-snug text-fg-muted">
            #!define switches decide which #!ifdef branches Kamailio reads. {on} on, {defines.filter((d) => d.kind !== "subst").length - on} off.
          </p>
        </div>
        <PanelCollapseButton />
        <button onClick={onClose} className="rounded p-1 text-fg-subtle hover:bg-surface-3 hover:text-fg" aria-label="Close">
          <X className="size-4" />
        </button>
      </div>
      <div className="flex items-center gap-2 border-b border-line px-4 py-2">
        <Segmented<Filter>
          value={filter}
          onChange={setFilter}
          options={[
            { value: "all", label: "All" },
            { value: "on", label: "On" },
            { value: "off", label: "Off" },
          ]}
        />
        <label className="flex h-7 min-w-0 flex-1 items-center gap-1.5 rounded-md border border-line bg-surface px-2">
          <Search className="size-3.5 shrink-0 text-fg-subtle" />
          <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Filter" className="min-w-0 flex-1 bg-transparent text-[12px] outline-none placeholder:text-fg-subtle" />
        </label>
      </div>
      <ul className="min-h-0 flex-1 space-y-2 overflow-y-auto p-3">
        {rows.map((d) => {
          const doc = defineDoc(d.name);
          const state = d.active ? "on" : d.commentedAt ? "off (commented out)" : "off";
          return (
            <li key={d.name} className="rounded-lg border border-line bg-surface p-2.5">
              <div className="flex items-center gap-2">
                <span className={cn("size-2 shrink-0 rounded-full", d.active ? "bg-ok" : "bg-fg-subtle/50")} />
                <code className="mono truncate text-[12.5px] font-semibold text-fg">{d.name}</code>
                <span className={cn("ml-auto shrink-0 rounded px-1.5 text-[10.5px] font-medium", d.active ? "bg-ok-soft text-ok" : "bg-surface-3 text-fg-subtle")}>{state}</span>
              </div>
              {d.value && d.active && <p className="mono mt-1 truncate text-[11.5px] text-fg-muted" title={maskValue(d.name, d.value)}>= {maskValue(d.name, d.value)}</p>}
              {doc ? (
                <>
                  <Md className="mt-1 text-[12px] leading-snug text-fg-muted">{doc.summary}</Md>
                  {doc.setting && <Md className="mt-1 text-[11.5px] text-fg-subtle">{`Controlled by: ${doc.setting}`}</Md>}
                </>
              ) : (
                d.usedAt.length > 0 && <div className="mt-1"><Missing /></div>
              )}
              <div className="mt-1.5 flex flex-wrap gap-x-3 gap-y-1 text-[11px] text-fg-subtle">
                {(d.definedAt ?? d.commentedAt) && (
                  <button className="mono hover:text-accent" onClick={() => { const at = (d.definedAt ?? d.commentedAt)!; onOpen(at.file, at.line); }}>
                    {d.definedAt ? "defined" : "commented out"} at {(d.definedAt ?? d.commentedAt)!.file}:{(d.definedAt ?? d.commentedAt)!.line}
                  </button>
                )}
                {d.usedAt.length > 0 && (
                  <span title={d.usedAt.map((u) => `${u.file}:${u.line} ${u.directive}`).join("\n")}>
                    tested by {d.usedAt.length} #!ifdef
                  </span>
                )}
              </div>
            </li>
          );
        })}
        {!rows.length && <li className="px-1 py-6 text-center text-[12px] text-fg-subtle">No defines match.</li>}
      </ul>
    </div>
  );
}
