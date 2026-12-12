// Explanation cards for the inspector: functions, routes, variables and
// defines from the routing-flow knowledge base, plus the read-only source.
import { useState } from "react";
import Editor from "@monaco-editor/react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { ChevronRight, ExternalLink, FileCode2 } from "lucide-react";
import "@/components/monaco/setup";
import { Spinner } from "@/components/ui";
import { cn } from "@/lib/utils";
import { useTheme } from "@/lib/theme";
import { defineDoc, fnDoc, routeDoc, transformDocs, varDoc, type RouteKind } from "@/lib/kamflow/kb";
import { humanPv } from "@/lib/kamflow/humanize";

export function Md({ children, className }: { children?: string; className?: string }) {
  if (!children) return null;
  return (
    <div className={cn("fx-md", className)}>
      <Markdown remarkPlugins={[remarkGfm]} components={{ a: (p) => <a {...p} target="_blank" rel="noreferrer" /> }}>
        {children}
      </Markdown>
    </div>
  );
}

export function Missing({ what }: { what?: string }) {
  return <p className="text-[12px] italic text-fg-subtle">No explanation yet{what ? ` for ${what}` : ""}.</p>;
}

export function Section({ title, children, className }: { title: string; children: React.ReactNode; className?: string }) {
  return (
    <section className={cn("space-y-2", className)}>
      <h4 className="text-[10.5px] font-semibold uppercase tracking-[0.07em] text-fg-subtle">{title}</h4>
      {children}
    </section>
  );
}

function Field({ label, children, tone }: { label: string; children: React.ReactNode; tone?: "warn" | "accent" }) {
  return (
    <div className={cn("rounded-md px-2.5 py-2", tone === "warn" ? "bg-warn-soft/60" : tone === "accent" ? "bg-accent-soft/60" : "bg-surface-2")}>
      <p className={cn("mb-0.5 text-[10.5px] font-semibold uppercase tracking-wide", tone === "warn" ? "text-warn" : tone === "accent" ? "text-accent" : "text-fg-subtle")}>{label}</p>
      {children}
    </div>
  );
}

/** FnCard explains one function; compact shows the summary with a toggle. */
export function FnCard({ name, component, compact, line }: { name: string; component: string; compact?: boolean; line?: React.ReactNode }) {
  const l = fnDoc(name, component);
  const [open, setOpen] = useState(!compact);
  const head = (
    <div className="flex items-center gap-2">
      {compact && <ChevronRight className={cn("size-3.5 shrink-0 text-fg-subtle transition-transform", open && "rotate-90")} />}
      <code className="mono text-[12.5px] font-semibold text-fg">{name}</code>
      {l && <span className="rounded bg-surface-3 px-1.5 text-[10.5px] text-fg-muted">{l.doc.module}</span>}
      {line && <span className="ml-auto shrink-0">{line}</span>}
    </div>
  );
  return (
    <div className="rounded-lg border border-line bg-surface p-2.5">
      {compact ? (
        <button className="block w-full text-left" onClick={() => setOpen(!open)}>
          {head}
        </button>
      ) : (
        head
      )}
      {!l ? (
        <div className="mt-1">
          <Missing />
        </div>
      ) : (
        <>
          <Md className="mt-1 text-[12.5px] leading-snug text-fg">{l.doc.summary}</Md>
          {open && (
            <div className="mt-2 space-y-2">
              {l.overload && (
                <Field label={`In the ${component.toUpperCase().replace("CSCF", "-CSCF")}`} tone="accent">
                  <Md>{l.overload}</Md>
                </Field>
              )}
              <Md>{l.doc.details}</Md>
              {!!l.doc.params?.length && (
                <Field label="Parameters">
                  <ul className="space-y-1">
                    {l.doc.params.map((p) => (
                      <li key={p.name} className="text-[12px] leading-snug text-fg-muted">
                        <code className="mono text-fg">{p.name}</code> — <Md className="inline [&_p]:inline">{p.doc}</Md>
                      </li>
                    ))}
                  </ul>
                </Field>
              )}
              {l.doc.returns && (
                <Field label="Returns">
                  <Md>{l.doc.returns}</Md>
                </Field>
              )}
              {l.doc.ims && (
                <Field label="IMS meaning">
                  <Md>{l.doc.ims}</Md>
                </Field>
              )}
              {l.doc.pitfalls && (
                <Field label="Pitfalls" tone="warn">
                  <Md>{l.doc.pitfalls}</Md>
                </Field>
              )}
              {l.doc.docUrl && (
                <a href={l.doc.docUrl} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-[12px] text-accent hover:underline">
                  <ExternalLink className="size-3" /> Kamailio {l.doc.module} documentation
                </a>
              )}
            </div>
          )}
        </>
      )}
    </div>
  );
}

/** RouteCard explains a route block. */
export function RouteCard({ component, kind, name, onRelated }: { component: string; kind: RouteKind; name: string; onRelated?: (name: string) => void }) {
  const d = routeDoc(component, kind, name);
  if (!d) return <Missing what={kind === "request_route" ? "request_route" : `${kind}[${name}]`} />;
  return (
    <div className="space-y-3">
      <p className="text-[14px] font-semibold leading-snug text-fg">{d.title}</p>
      <Md>{d.purpose}</Md>
      {d.steps && (
        <Field label="Step by step">
          <Md>{d.steps}</Md>
        </Field>
      )}
      {d.ims && (
        <Field label="IMS context">
          <Md>{d.ims}</Md>
        </Field>
      )}
      {!!d.related?.length && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-[11px] text-fg-subtle">Related:</span>
          {d.related.map((r) => (
            <button key={r} onClick={() => onRelated?.(r)} className="mono rounded-md border border-line bg-surface-2 px-1.5 py-0.5 text-[11px] text-fg-muted hover:border-accent hover:text-accent">
              {r}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

/** VarList explains the pseudo-variables a statement uses. */
export function VarList({ pvs }: { pvs: string[] }) {
  if (!pvs.length) return null;
  return (
    <ul className="space-y-1.5">
      {pvs.map((pv) => {
        const d = varDoc(pv);
        const trs = transformDocs(pv);
        return (
          <li key={pv} className="rounded-md bg-surface-2 px-2.5 py-1.5">
            <div className="flex items-baseline gap-2">
              <code className="mono truncate text-[12px] text-fg">{pv}</code>
              <span className="ml-auto shrink-0 text-[11px] text-fg-subtle">{humanPv(pv)}</span>
            </div>
            {d ? <Md className="mt-0.5 text-[12px] leading-snug text-fg-muted">{d.summary}</Md> : <Missing />}
            {trs.map((t) => (
              <p key={t.name} className="mt-0.5 text-[12px] leading-snug text-fg-muted">
                <code className="mono text-fg">{t.name}</code> {t.summary}
              </p>
            ))}
          </li>
        );
      })}
    </ul>
  );
}

/** DefineLine explains one preprocessor define. */
export function DefineLine({ name, on }: { name: string; on?: boolean }) {
  const d = defineDoc(name);
  return (
    <div className="rounded-md bg-surface-2 px-2.5 py-1.5">
      <div className="flex items-center gap-2">
        <code className="mono text-[12px] font-semibold text-fg">{name}</code>
        {on !== undefined && (
          <span className={cn("rounded px-1.5 text-[10.5px] font-medium", on ? "bg-ok-soft text-ok" : "bg-surface-3 text-fg-subtle")}>{on ? "on" : "off"}</span>
        )}
      </div>
      {d ? (
        <>
          <Md className="mt-0.5 text-[12px] leading-snug text-fg-muted">{d.summary}</Md>
          {d.setting && <p className="mt-0.5 text-[11.5px] text-fg-subtle">Set by: {d.setting}</p>}
        </>
      ) : (
        <Missing />
      )}
    </div>
  );
}

/** SourceSnippet shows the exact lines, read-only, with the file's own line numbers. */
export function SourceSnippet({ text, file, line, endLine, onOpen }: { text: string; file: string; line: number; endLine: number; onOpen?: () => void }) {
  const [theme] = useTheme();
  const all = text.split("\n");
  const last = Math.min(endLine, line + 79, all.length);
  const lines = all.slice(line - 1, last);
  const height = Math.min(lines.length, 18) * 19 + 14;
  return (
    <div className="overflow-hidden rounded-lg border border-line">
      <div className="flex items-center gap-2 border-b border-line bg-surface-2 px-2.5 py-1.5">
        <FileCode2 className="size-3.5 text-fg-subtle" />
        <span className="mono truncate text-[11.5px] text-fg-muted">
          {file}:{line}
          {last > line ? `–${last}` : ""}
        </span>
        {onOpen && (
          <button onClick={onOpen} className="ml-auto shrink-0 text-[11.5px] font-medium text-accent hover:underline">
            Open in editor at line {line}
          </button>
        )}
      </div>
      <Editor
        height={height}
        value={lines.join("\n")}
        language="kamailio"
        theme={theme === "dark" ? "easyims-dark" : "easyims-light"}
        loading={<Spinner />}
        options={{
          readOnly: true,
          domReadOnly: true,
          lineNumbers: (n: number) => String(n + line - 1),
          lineNumbersMinChars: 4,
          minimap: { enabled: false },
          scrollBeyondLastLine: false,
          folding: false,
          renderLineHighlight: "none",
          contextmenu: false,
          overviewRulerLanes: 0,
          hideCursorInOverviewRuler: true,
          stickyScroll: { enabled: false },
          fontSize: 12,
          lineHeight: 19,
          padding: { top: 6, bottom: 6 },
          scrollbar: { alwaysConsumeMouseWheel: false, verticalScrollbarSize: 8, horizontalScrollbarSize: 8 },
          fontFamily: "ui-monospace, SFMono-Regular, 'Cascadia Mono', 'Segoe UI Mono', Menlo, Consolas, monospace",
          automaticLayout: true,
        }}
      />
    </div>
  );
}
