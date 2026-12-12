// The side panel: what the selected block or step does, in words, with the
// exact source lines and a jump to the editor.
import { useMemo } from "react";
import { ArrowRight, MousePointerClick, X } from "lucide-react";
import { Button } from "@/components/ui";
import { cn } from "@/lib/utils";
import type { RouteBlock, Stmt } from "@/lib/kamflow/ast";
import type { CfgNode } from "@/lib/kamflow/cfg";
import { routeTitle } from "@/lib/kamflow/cfg";
import type { FollowResult } from "@/lib/kamflow/follow";
import { callsOf, fnsOf, humanCond, pvsOf } from "@/lib/kamflow/humanize";
import type { ComponentModel } from "@/lib/kamflow/model";
import { routeLinks, type OvNode } from "@/lib/kamflow/overview";
import { DefineLine, FnCard, Md, RouteCard, Section, SourceSnippet, VarList } from "./Explain";
import { ICONS } from "./nodes";
import { kindLabel } from "./visual";

export interface InspectorProps {
  component: string;
  model: ComponentModel;
  texts: Record<string, string>;
  cfg?: CfgNode;
  ov?: OvNode;
  /** The route being drawn (route view), shown when nothing is selected. */
  route?: RouteBlock;
  follow?: FollowResult;
  onOpen: (file: string, line: number) => void;
  onDrill: (routeId: string) => void;
  onClose: () => void;
}

const ENTRY_TEXT: Record<string, string> = {
  sip: "Kamailio runs `request_route` for every SIP request that arrives (initial and in-dialog), after the core has parsed it. Everything else is reached from here.",
  reply: "Replies run through the transaction's own reply handler (armed with `t_on_reply`) and, when one is defined, the main `onreply_route` first.",
  timer: "A timer runs this route on its own, without a SIP message: an htable entry expiring, or an rtimer interval.",
  http: "An HTTP request to Kamailio's embedded server (xhttp or nghttp2), such as the Prometheus scrape or a 5G notification.",
  startup: "Runs once when Kamailio starts (or when a module finishes loading), before any traffic.",
  rpc: "An XML-RPC management request.",
  event: "A module raises this event route when something happens outside the normal request flow.",
};

function Header({ icon, kicker, title, where, onClose, onOpen }: { icon: string; kicker: string; title: string; where?: { file: string; line: number }; onClose: () => void; onOpen?: () => void }) {
  const Icon = ICONS[icon] ?? ICONS.box;
  return (
    <div className="flex items-start gap-3 border-b border-line px-4 py-3">
      <span className="mt-0.5 grid size-8 shrink-0 place-items-center rounded-lg bg-surface-2 text-fg-muted">
        <Icon className="size-4" />
      </span>
      <div className="min-w-0 flex-1">
        <p className="text-[10.5px] font-semibold uppercase tracking-[0.07em] text-fg-subtle">{kicker}</p>
        <h3 className="text-[14px] font-semibold leading-snug text-fg">{title}</h3>
        {where && (
          <button onClick={onOpen} className="mono mt-0.5 text-[11.5px] text-fg-subtle hover:text-accent">
            {where.file}:{where.line}
          </button>
        )}
      </div>
      <button onClick={onClose} className="rounded p-1 text-fg-subtle hover:bg-surface-3 hover:text-fg" aria-label="Close">
        <X className="size-4" />
      </button>
    </div>
  );
}

function FollowNote({ follow, stmts, routeId }: { follow?: FollowResult; stmts?: Stmt[]; routeId?: string }) {
  if (!follow) return null;
  let mark = routeId ? follow.routes.get(routeId) : undefined;
  for (const s of stmts ?? []) {
    const m = follow.stmts.get(s.id);
    if (m === "path" || (m && !mark)) mark = m;
  }
  const dec = stmts?.[0] ? follow.decided.get(stmts[0].id) : undefined;
  return (
    <div className={cn("rounded-lg border px-3 py-2 text-[12px] leading-snug", mark === "path" ? "border-accent/40 bg-accent-soft/50 text-fg" : "border-line bg-surface-2 text-fg-muted")}>
      <span className="font-medium">{follow.scenario.label}: </span>
      {mark === "path" ? "on the likely path." : mark === "maybe" ? "possibly reached (an earlier condition can't be decided statically)." : "not reached."}
      {dec !== undefined && mark && (
        <span className="block mt-0.5">
          {dec === null ? "This condition can't be decided from the message type alone; both branches stay possible." : `Decided: ${dec.replace(/case:/g, "case ").replace(/\|/g, ", ").replace("nomatch", "no case matches")}.`}
        </span>
      )}
    </div>
  );
}

function GuardList({ guards, model }: { guards?: string[]; model: ComponentModel }) {
  if (!guards?.length) return null;
  return (
    <Section title="Only with these defines">
      <div className="space-y-1.5">
        {guards.map((g) => {
          const name = g.replace(/^not /, "");
          const d = model.defines.find((x) => x.name === name);
          return <DefineLine key={g} name={name} on={d?.active} />;
        })}
      </div>
    </Section>
  );
}

function ScriptComment({ text }: { text?: string }) {
  if (!text) return null;
  return (
    <Section title="Comment in the script">
      <blockquote className="whitespace-pre-line border-l-2 border-line-strong pl-3 text-[12px] italic leading-relaxed text-fg-muted">{text}</blockquote>
    </Section>
  );
}

function stmtFns(s: Stmt): string[] {
  const out = new Set<string>();
  if (s.k === "call") {
    out.add(s.name);
    s.args.forEach((a) => fnsOf(a, out));
  }
  if (s.k === "if" || s.k === "while") fnsOf(s.cond, out);
  if (s.k === "switch") fnsOf(s.expr, out);
  if (s.k === "assign") for (const c of callsOf(s.rhs)) out.add(c.name);
  if (s.k === "route") out.add("route");
  if (s.k === "exit" || s.k === "drop" || s.k === "return" || s.k === "break") out.add(s.k);
  return [...out];
}

export function Inspector(p: InspectorProps) {
  const { component, model, texts, cfg, ov, route, follow, onOpen, onDrill, onClose } = p;
  const callers = useMemo(() => {
    const target = ov?.route ?? (cfg?.kind === "start" ? route : undefined);
    if (!target) return [];
    const out: { from: RouteBlock; line: number; kind: string }[] = [];
    for (const r of model.byId.values()) for (const l of routeLinks(model, r)) if (l.target === target.id && !l.inactive) out.push({ from: r, line: l.stmt.line, kind: l.kind });
    return out;
  }, [model, ov, cfg, route]);

  // ---- overview: entry point ----
  if (ov?.kind === "entry") {
    return (
      <Panel>
        <Header icon={ov.trigger ?? "event"} kicker="Entry point" title={ov.title} onClose={onClose} />
        <Body>
          <Md>{ENTRY_TEXT[ov.trigger ?? "event"]}</Md>
          {ov.sub && <p className="mono text-[11.5px] text-fg-subtle">{ov.sub}</p>}
        </Body>
      </Panel>
    );
  }
  if (ov?.kind === "missing") {
    return (
      <Panel>
        <Header icon="missing" kicker="Not defined" title={ov.title} onClose={onClose} />
        <Body>
          <p className="text-[12.5px] text-fg-muted">The scripts reference this route but no file of this component defines it. Kamailio refuses to start when a called route is missing; check the include_file lines and the #!ifdef branches around the definition.</p>
        </Body>
      </Panel>
    );
  }

  // ---- route block (overview node, or the route view's start / nothing selected) ----
  const r = ov?.route ?? (cfg?.kind === "start" || !cfg ? route : undefined);
  if (r && (!cfg || cfg.kind === "start")) {
    const links = routeLinks(model, r).filter((l) => !l.inactive);
    const uniq = [...new Map(links.map((l) => [l.target + l.kind, l])).values()];
    return (
      <Panel>
        <Header icon={r.kind === "event_route" ? "event" : r.kind === "request_route" ? "sip" : "route"} kicker={kindLabel(r.kind)} title={routeTitle(r)} where={{ file: r.file, line: r.line }} onOpen={() => onOpen(r.file, r.line)} onClose={onClose} />
        <Body>
          {ov && (
            <Button variant="primary" size="sm" onClick={() => onDrill(r.id)} className="w-full">
              Open the flow of {r.kind === "request_route" ? "request_route" : r.name} <ArrowRight className="size-3.5" />
            </Button>
          )}
          <FollowNote follow={follow} routeId={r.id} />
          {r.inactive && (
            <p className="rounded-lg bg-surface-2 px-3 py-2 text-[12px] text-fg-muted">
              Defined in an inactive branch (needs {r.guard}); Kamailio doesn't load it on this site.
            </p>
          )}
          <RouteCard component={component} kind={r.kind} name={r.name} onRelated={(n) => model.byId.has(`route:${n}`) && onDrill(`route:${n}`)} />
          <ScriptComment text={r.comment} />
          {(callers.length > 0 || uniq.length > 0) && (
            <Section title="Connections">
              <ul className="space-y-1">
                {callers.map((c, i) => (
                  <li key={`c${i}`}>
                    <button onClick={() => onDrill(c.from.id)} className="flex w-full items-center gap-2 rounded-md px-2 py-1 text-left text-[12px] hover:bg-surface-2">
                      <span className="w-16 shrink-0 text-fg-subtle">{c.kind === "call" ? "called by" : c.kind === "async" ? "resumed by" : "armed by"}</span>
                      <span className="mono truncate text-fg">{routeTitle(c.from)}</span>
                      <span className="mono ml-auto text-[11px] text-fg-subtle">:{c.line}</span>
                    </button>
                  </li>
                ))}
                {uniq.map((l, i) => (
                  <li key={`l${i}`}>
                    <button onClick={() => model.byId.has(l.target) && onDrill(l.target)} className="flex w-full items-center gap-2 rounded-md px-2 py-1 text-left text-[12px] hover:bg-surface-2">
                      <span className="w-16 shrink-0 text-fg-subtle">{l.kind === "call" ? "calls" : l.kind === "async" ? "resumes in" : l.label}</span>
                      <span className="mono truncate text-fg">{l.target.replace(/^route:/, "")}</span>
                      <span className="mono ml-auto text-[11px] text-fg-subtle">:{l.stmt.line}</span>
                    </button>
                  </li>
                ))}
              </ul>
            </Section>
          )}
          <GuardList guards={r.guards} model={model} />
          <Section title="Source">
            <SourceSnippet text={texts[r.file] ?? ""} file={r.file} line={r.line} endLine={Math.min(r.endLine, r.line + 40)} onOpen={() => onOpen(r.file, r.line)} />
          </Section>
        </Body>
      </Panel>
    );
  }

  if (!cfg) {
    return (
      <Panel>
        <Header icon="box" kicker="Routing flow" title="Select a block" onClose={onClose} />
        <Body>
          <div className="flex items-start gap-3 rounded-lg bg-surface-2 p-3 text-[12.5px] leading-relaxed text-fg-muted">
            <MousePointerClick className="mt-0.5 size-4 shrink-0 text-fg-subtle" />
            <p>Click a block to see what it does, where it is in the script and what it connects to. Double-click a route to open its own flow.</p>
          </div>
        </Body>
      </Panel>
    );
  }

  // ---- route view: one node ----
  const first = cfg.stmts[0];
  const kicker =
    cfg.kind === "decision" ? "Condition" : cfg.kind === "switch" ? "Switch" : cfg.kind === "loop" ? "Loop" : cfg.kind === "action" ? "Steps" : cfg.kind === "io" ? "External I/O" : cfg.kind === "async" ? "Async external call" : cfg.kind === "call" ? "Route call" : cfg.kind === "arm" ? "Transaction handler" : cfg.kind === "reply" ? "SIP reply" : cfg.kind === "relay" ? "Relay" : cfg.kind === "inactive" ? "Inactive #!ifdef branch" : cfg.kind === "end" ? "End" : cfg.kind === "unparsed" ? "Not understood" : "Exit";
  const target = cfg.target ? model.byId.get(cfg.target) : undefined;
  const fnNames = [...new Set(cfg.stmts.flatMap(stmtFns))];
  const pvs = [...new Set(cfg.stmts.flatMap((s) => [...pvsOf(s)]))];
  const snippet = cfg.kind === "end" ? undefined : { line: cfg.line, endLine: cfg.kind === "decision" || cfg.kind === "switch" || cfg.kind === "loop" ? Math.min(cfg.endLine, cfg.line + 2) : cfg.endLine };

  return (
    <Panel>
      <Header icon={cfg.kind === "io" || cfg.kind === "async" ? "io" : cfg.kind} kicker={kicker} title={cfg.kind === "action" ? `${cfg.items.filter((i) => !i.log).length} steps` : cfg.title} where={{ file: cfg.file, line: cfg.line }} onOpen={() => onOpen(cfg.file, cfg.line)} onClose={onClose} />
      <Body>
        <FollowNote follow={follow} stmts={cfg.stmts} />
        {(cfg.kind === "decision" || cfg.kind === "loop") && first && (first.k === "if" || first.k === "while") && (
          <Section title="Condition">
            <code className="mono block whitespace-pre-wrap break-words rounded-md bg-surface-2 px-2.5 py-2 text-[12px] text-fg">{first.condSrc}</code>
            <p className="text-[12.5px] leading-snug text-fg">
              <span className="text-fg-subtle">Reads as: </span>
              {humanCond(first.cond)}
            </p>
            <p className="text-[11.5px] text-fg-subtle">“yes” follows the branch where this is true, “no” the other one{first.k === "while" ? "; the loop repeats while it is true" : ""}.</p>
          </Section>
        )}
        {cfg.kind === "switch" && first?.k === "switch" && (
          <Section title="Switch">
            <code className="mono block rounded-md bg-surface-2 px-2.5 py-2 text-[12px] text-fg">switch ({first.exprSrc})</code>
            <p className="text-[12px] leading-snug text-fg-muted">Jumps to the case whose value equals the expression; a case without break falls through into the next one.</p>
          </Section>
        )}
        {cfg.kind === "call" && (
          <Section title={`What ${cfg.title} does`}>
            {target ? (
              <>
                <RouteCard component={component} kind={target.kind} name={target.name} />
                <Button variant="secondary" size="sm" onClick={() => onDrill(target.id)}>
                  Open the flow of {target.name} <ArrowRight className="size-3.5" />
                </Button>
              </>
            ) : (
              <p className="text-[12px] text-err">No route named {cfg.title} is defined in these files.</p>
            )}
          </Section>
        )}
        {(cfg.kind === "arm" || cfg.kind === "async") && target && (
          <Section title={cfg.kind === "arm" ? "The handler" : "Resumes in"}>
            <RouteCard component={component} kind={target.kind} name={target.name} />
            <Button variant="secondary" size="sm" onClick={() => onDrill(target.id)}>
              Open the flow of {target.name} <ArrowRight className="size-3.5" />
            </Button>
          </Section>
        )}
        {cfg.kind === "inactive" && first?.k === "inactive" && (
          <Section title="Why it's greyed out">
            <p className="text-[12.5px] leading-snug text-fg-muted">
              This branch only exists when <code className="mono text-fg">{first.guard}</code> holds. On this site it doesn't, so Kamailio skips these lines when it reads the script{first.partial ? "; the branch isn't a complete block on its own (it opens or closes a block of the surrounding code), so it can't be drawn as a flow" : ""}.
            </p>
            <DefineLine name={first.guard.replace(/^not /, "")} on={model.defines.find((d) => d.name === first.guard.replace(/^not /, ""))?.active} />
          </Section>
        )}
        {cfg.kind === "action" && (
          <Section title="Steps, in order">
            <ol className="space-y-1.5">
              {cfg.items.map((it, i) => (
                <li key={i} className={cn(it.log && "opacity-70")}>
                  {it.fn ? (
                    <FnCard
                      name={it.fn}
                      component={component}
                      compact
                      line={
                        <button className="mono text-[11px] text-fg-subtle hover:text-accent" onClick={(e) => { e.stopPropagation(); onOpen(it.stmt.file, it.stmt.line); }}>
                          :{it.stmt.line}
                        </button>
                      }
                    />
                  ) : (
                    <div className="rounded-lg border border-line bg-surface p-2.5">
                      <div className="flex items-baseline gap-2">
                        <code className="mono min-w-0 flex-1 break-words text-[12px] text-fg">{it.text}</code>
                        <button className="mono shrink-0 text-[11px] text-fg-subtle hover:text-accent" onClick={() => onOpen(it.stmt.file, it.stmt.line)}>
                          :{it.stmt.line}
                        </button>
                      </div>
                      {it.stmt.k === "assign" && <p className="mt-0.5 text-[11.5px] text-fg-subtle">Sets {it.stmt.lhs}.</p>}
                    </div>
                  )}
                  {it.stmt.comment && <p className="mt-1 pl-2 text-[11.5px] italic text-fg-subtle">{it.stmt.comment}</p>}
                </li>
              ))}
            </ol>
          </Section>
        )}
        {cfg.kind !== "action" && cfg.kind !== "call" && cfg.kind !== "inactive" && fnNames.length > 0 && (
          <Section title={fnNames.length === 1 ? "Function" : "Functions"}>
            <div className="space-y-2">
              {fnNames.map((n, i) => (
                <FnCard key={n} name={n} component={component} compact={i > 0 || cfg.kind === "decision"} />
              ))}
            </div>
          </Section>
        )}
        {pvs.length > 0 && cfg.kind !== "inactive" && (
          <Section title="Variables">
            <VarList pvs={pvs.slice(0, 16)} />
          </Section>
        )}
        <ScriptComment text={cfg.stmts.map((s) => s.comment).filter(Boolean)[0] ?? (cfg.kind === "end" ? undefined : undefined)} />
        <GuardList guards={cfg.guards} model={model} />
        {snippet && (
          <Section title="Source">
            <SourceSnippet text={texts[cfg.file] ?? ""} file={cfg.file} line={snippet.line} endLine={snippet.endLine} onOpen={() => onOpen(cfg.file, cfg.line)} />
          </Section>
        )}
      </Body>
    </Panel>
  );
}

function Panel({ children }: { children: React.ReactNode }) {
  return <div className="flex h-full min-h-0 flex-col">{children}</div>;
}
function Body({ children }: { children: React.ReactNode }) {
  return <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-4 py-3">{children}</div>;
}
