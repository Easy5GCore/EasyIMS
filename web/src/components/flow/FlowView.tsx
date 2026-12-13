// Routing flow: a read-only, interactive flowchart of a CSCF's Kamailio
// scripts. The overview shows route blocks and how they hand off to each
// other; drilling into a route shows its decisions and steps. Never edits files.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQueries } from "@tanstack/react-query";
import { Background, BackgroundVariant, Controls, MiniMap, Panel, ReactFlow, ReactFlowProvider, useReactFlow, type NodeChangeset } from "@xyflow/react";
import "@xyflow/react/dist/base.css";
import "./flow.css";
import { ArrowDown, ArrowRight, BookOpen, ChevronRight, Footprints, GitFork, Info, ListTree, Map as MapIcon, Maximize2, Minimize2, Search, SlidersHorizontal, X } from "lucide-react";
import { api, unwrap, type ManagedFile } from "@/lib/api";
import { useTheme } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { Badge, Button, Empty, ErrorBox, Segmented, Spinner, Switch, Tip } from "@/components/ui";
import { analyze, isScriptFile, walk } from "@/lib/kamflow/model";
import { routeGraph, routeTitle } from "@/lib/kamflow/cfg";
import { overviewGraph } from "@/lib/kamflow/overview";
import { follow as runFollow, SCENARIOS } from "@/lib/kamflow/follow";
import type { RouteBlock, Stmt } from "@/lib/kamflow/ast";
import { FlowEdge, FlowNode, Markers, type VNode } from "./nodes";
import { buildOverview, buildRoute, decorate, initialNodes, type Built } from "./visual";
import type { Dir, LayoutResult } from "@/lib/flowlayout/geometry";
import { prepareLayout, runLayout } from "./run-layout";
import { Inspector } from "./Inspector";
import { DefinesPanel } from "./DefinesPanel";
import { Legend } from "./Legend";
import { SidePanel } from "@/components/layout/SidePanel";

const nodeTypes = { flow: FlowNode };
const DIR_KEY = "easyims.flow.dir";
type Size = { width: number; height: number };
const iconBtn = "inline-flex size-7 shrink-0 items-center justify-center rounded-md text-fg-subtle hover:bg-surface-3 hover:text-accent";
const edgeTypes = { flow: FlowEdge };

export interface FlowViewProps {
  component: string;
  title: string;
  files: ManagedFile[];
  /** The main cfg, relative to the component root. */
  entry?: string;
  /** Absolute path of the file in focus; omit for the whole component. */
  focus?: string;
  onOpenInEditor: (path: string, line: number) => void;
}

type Source = "draft" | "live";

interface Hit {
  route: RouteBlock;
  stmt?: Stmt;
  text: string;
}

export default function FlowView(props: FlowViewProps) {
  return (
    <ReactFlowProvider>
      <FlowViewInner {...props} />
    </ReactFlowProvider>
  );
}

function FlowViewInner({ component, title, files, entry, focus, onOpenInEditor }: FlowViewProps) {
  const scripts = useMemo(() => files.filter((f) => isScriptFile(f.rel) && !f.rel.startsWith("/")), [files]);
  // The layout worker starts while the scripts load.
  useEffect(prepareLayout, []);
  const results = useQueries({
    queries: scripts.map((f) => ({
      queryKey: ["file", component, f.path, false],
      queryFn: () => unwrap(api.GET("/config/components/{component}/file", { params: { path: { component }, query: { path: f.path } } })),
      staleTime: 15_000,
    })),
  });
  const loading = results.some((r) => r.isLoading);
  const error = results.find((r) => r.error)?.error;
  const anyDraft = results.some((r) => r.data?.draft !== undefined && r.data?.draft !== null);
  const [source, setSource] = useState<Source>("draft");
  const sig = results.map((r) => `${r.dataUpdatedAt}`).join(",") + source;
  const texts = useMemo(() => {
    const t: Record<string, string> = {};
    results.forEach((r, i) => {
      if (!r.data) return;
      t[scripts[i].rel] = source === "live" ? r.data.live : (r.data.draft ?? r.data.live);
    });
    return t;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sig]);
  const entryRel = entry ?? scripts.find((f) => f.rel === `kamailio_${component}.cfg`)?.rel ?? scripts[0]?.rel ?? "";
  const model = useMemo(() => (loading ? undefined : analyze({ component, entry: entryRel, files: texts })), [component, entryRel, texts, loading]);
  const focusRel = focus ? files.find((f) => f.path === focus)?.rel : undefined;

  if (error) return <ErrorBox error={error} className="m-4" />;
  if (loading || !model) {
    return (
      <div className="grid h-full place-items-center">
        <Spinner />
      </div>
    );
  }
  return (
    <Flow
      key={focusRel ?? "*"}
      component={component}
      title={title}
      model={model}
      texts={texts}
      focusRel={focusRel}
      files={files}
      source={source}
      setSource={anyDraft ? setSource : undefined}
      onOpenInEditor={onOpenInEditor}
    />
  );
}

function Flow({
  component,
  title,
  model,
  texts,
  focusRel,
  files,
  source,
  setSource,
  onOpenInEditor,
}: {
  component: string;
  title: string;
  model: ReturnType<typeof analyze>;
  texts: Record<string, string>;
  focusRel?: string;
  files: ManagedFile[];
  source: Source;
  setSource?: (s: Source) => void;
  onOpenInEditor: (path: string, line: number) => void;
}) {
  const [theme] = useTheme();
  const [scope, setScope] = useState<"file" | "component">(focusRel ? "file" : "component");
  const [trail, setTrail] = useState<string[]>([]);
  const [selected, setSelected] = useState<string>();
  const [hover, setHover] = useState<string>();
  const [showInactive, setShowInactive] = useState(false);
  const [showLogs, setShowLogs] = useState(false);
  const [scenarioId, setScenarioId] = useState("");
  const [query, setQuery] = useState("");
  const [searchOpen, setSearchOpen] = useState(false);
  const [panel, setPanel] = useState<"inspector" | "defines" | "none">("inspector");
  // The legend: open unless the user closed it (kept in this browser), and
  // folded away by itself when, once a view is framed, it would cover nodes.
  const [legendPref, setLegendPref] = useState(() => localStorage.getItem(LEGEND_KEY) !== "closed");
  const [legendCrowded, setLegendCrowded] = useState(false);
  const legendRef = useRef<HTMLDivElement>(null);
  const legend = legendPref && !legendCrowded;
  const setLegend = (open: boolean) => {
    setLegendPref(open);
    setLegendCrowded(false);
    try {
      localStorage.setItem(LEGEND_KEY, open ? "open" : "closed");
    } catch {
      // Private mode: the choice lasts for this page only.
    }
  };
  const [pendingFocus, setPendingFocus] = useState<number>();
  const [dir, setDirState] = useState<Dir>(() => {
    try {
      return localStorage.getItem(DIR_KEY) === "TB" ? "TB" : "LR";
    } catch {
      return "LR";
    }
  });
  const setDir = (d: Dir) => {
    setDirState(d);
    try {
      localStorage.setItem(DIR_KEY, d);
    } catch {
      /* storage blocked: just this page */
    }
  };
  const [hoverEdge, setHoverEdge] = useState<string>();
  const [pinEdge, setPinEdge] = useState<string>();
  const [full, setFull] = useState(false);

  const fileRoutes = focusRel ? model.files.get(focusRel)?.routes ?? [] : [];
  const current = trail.length ? model.byId.get(trail[trail.length - 1]) : undefined;
  const fileScope = scope === "file" && !!focusRel;

  const built: Built | undefined = useMemo(() => {
    if (current) return buildRoute(routeGraph(model, current, { showInactive, showLogs }), component, dir);
    const ov = overviewGraph(model, { file: fileScope ? focusRel : undefined, showInactive });
    if (!ov.nodes.length) return undefined;
    return buildOverview(ov, component, dir);
  }, [model, current, showInactive, showLogs, fileScope, focusRel, component, dir]);

  // Nodes size to their content. React Flow measures them (reported through
  // onNodesChange), the layout runs on those sizes (in a worker) and again
  // when a size changes (text, theme, direction); until then they're hidden.
  // The sizes go back on the nodes so React Flow keeps them across renders.
  const builtRef = useRef(built);
  builtRef.current = built;
  const [dims, setDims] = useState<{ built?: Built; m: Record<string, Size> }>({ m: {} });
  const sizes = dims.built === built ? dims.m : undefined;
  const onNodesChange = useCallback((changes: NodeChangeset<VNode>) => {
    const ds = changes.getByType("dimensions");
    if (!ds.length) return;
    setDims((d) => {
      const b = builtRef.current;
      let m = d.built === b ? d.m : {};
      let changed = d.built !== b;
      for (const c of ds) {
        if (!c.dimensions) continue;
        const o = m[c.id];
        if (o && o.width === c.dimensions.width && o.height === c.dimensions.height) continue;
        if (!changed || m === d.m) m = { ...m };
        changed = true;
        m[c.id] = { width: c.dimensions.width, height: c.dimensions.height };
      }
      return changed ? { built: b, m } : d;
    });
  }, []);
  const sizeKey = useMemo(() => {
    if (!built || !sizes) return undefined;
    let k = "";
    for (const n of built.nodes) {
      const m = sizes[n.id];
      if (!m) return undefined;
      k += `${Math.round(m.width)}x${Math.round(m.height)};`;
    }
    return k;
  }, [built, sizes]);
  const sizesRef = useRef(sizes);
  sizesRef.current = sizes;
  const [lay, setLay] = useState<{ built: Built; res: LayoutResult; initial: string[] }>();
  const [layErr, setLayErr] = useState<{ built: Built; error: unknown }>();
  const [shown, setShown] = useState<object>();
  const laid = lay && lay.built === built ? lay : undefined;
  const layoutError = layErr && layErr.built === built ? layErr.error : undefined;
  // Once a view is framed (a new layout, drilling in or out, full screen),
  // fold the legend away if it would cover a node. The legend stays laid out,
  // invisible, while folded, so its place can be measured.
  useEffect(() => {
    if (!shown) return;
    let f = requestAnimationFrame(() => {
      f = requestAnimationFrame(() => setLegendCrowded(legendCovers(legendRef.current)));
    });
    // Entering or leaving full screen frames again a little later.
    const t = window.setTimeout(() => setLegendCrowded(legendCovers(legendRef.current)), 400);
    return () => {
      cancelAnimationFrame(f);
      window.clearTimeout(t);
    };
  }, [shown, full]);
  useEffect(() => {
    const m = sizesRef.current;
    if (!built || !sizeKey || !m) return;
    let live = true;
    const boxes = built.nodes.map((n) => ({ id: n.id, width: m[n.id].width, height: m[n.id].height }));
    runLayout({ boxes, links: built.links, dir: built.dir }).then(
      (res) => {
        if (live) setLay({ built, res, initial: initialNodes(built, res) });
      },
      (error: unknown) => {
        if (live) setLayErr({ built, error });
      },
    );
    return () => {
      live = false;
    };
  }, [built, sizeKey]);
  useEffect(() => setPinEdge(undefined), [built]);

  const scenario = SCENARIOS.find((s) => s.id === scenarioId);
  const followRes = useMemo(() => (scenario ? runFollow(model, scenario) : undefined), [model, scenario]);

  // Search across every route of the component.
  const hits: Hit[] = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (q.length < 2) return [];
    const out: Hit[] = [];
    for (const r of model.byId.values()) {
      if (r.inactive && !showInactive) continue;
      if (routeTitle(r).toLowerCase().includes(q)) out.push({ route: r, text: routeTitle(r) });
      walk(
        r.body,
        (s) => {
          if (out.length > 200) return;
          if (s.k === "inactive" || s.k === "block") return;
          if (s.src.toLowerCase().includes(q)) out.push({ route: r, stmt: s, text: s.src.split("\n")[0].trim() });
        },
        false,
        !showInactive,
      );
    }
    return out;
  }, [query, model, showInactive]);

  const matches = useMemo(() => {
    if (!built || !query.trim()) return undefined;
    const set = new Set<string>();
    const ids = new Set(hits.filter((h) => h.stmt).map((h) => h.stmt!.id));
    const routesHit = new Set(hits.map((h) => h.route.id));
    if (built.cfg) for (const [id, n] of built.cfg) if (n.stmts.some((s) => ids.has(s.id)) || (n.kind === "start" && routesHit.has(current?.id ?? ""))) set.add(id);
    if (built.ov) for (const [id, n] of built.ov) if (n.route && routesHit.has(n.route.id)) set.add(id);
    return set;
  }, [built, hits, query, current]);

  const view = useMemo(() => {
    if (!built) return undefined;
    const v = decorate(built, { selected, hover, matches, follow: followRes, edge: hoverEdge ?? pinEdge });
    if (!laid) return { nodes: v.nodes.map((n) => ({ ...n, measured: sizes?.[n.id] })), edges: v.edges };
    return {
      nodes: v.nodes.map((n) => ({ ...n, position: laid.res.nodes[n.id] ?? n.position, measured: sizes?.[n.id] })),
      edges: v.edges.map((e) => {
        const r = laid.res.edges[e.id];
        return r && e.data ? { ...e, data: { ...e.data, points: r.points, labelAt: r.label } } : e;
      }),
    };
  }, [built, laid, sizes, selected, hover, matches, followRes, hoverEdge, pinEdge]);

  // Full screen: the page goes full screen (so menus and tooltips, which
  // render at the end of the page, still show) and the flow covers it.
  const entered = useRef(false);
  const enterFull = () => {
    setFull(true);
    if (document.fullscreenEnabled && !document.fullscreenElement && document.documentElement.requestFullscreen) {
      document.documentElement
        .requestFullscreen()
        .then(() => (entered.current = true))
        .catch(() => {
          /* the overlay alone */
        });
    }
  };
  const exitFull = useCallback(() => {
    setFull(false);
    if (entered.current && document.fullscreenElement) document.exitFullscreen().catch(() => {});
    entered.current = false;
  }, []);
  useEffect(() => {
    if (!full) return;
    const onChange = () => {
      if (!document.fullscreenElement && entered.current) {
        entered.current = false;
        setFull(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.defaultPrevented && !document.fullscreenElement) setFull(false);
    };
    document.addEventListener("fullscreenchange", onChange);
    window.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("fullscreenchange", onChange);
      window.removeEventListener("keydown", onKey);
    };
  }, [full]);
  useEffect(() => () => {
    if (entered.current && document.fullscreenElement) document.exitFullscreen().catch(() => {});
  }, []);

  const drill = useCallback(
    (id: string) => {
      if (!model.byId.has(id)) return;
      setTrail((t) => {
        const i = t.indexOf(id);
        return i >= 0 ? t.slice(0, i + 1) : [...t, id];
      });
      setSelected(undefined);
      setPanel((p) => (p === "none" ? "inspector" : p));
    },
    [model],
  );

  // After navigating to a search hit: select the node holding the statement.
  useEffect(() => {
    if (pendingFocus === undefined || !built?.cfg) return;
    for (const [id, n] of built.cfg) {
      if (n.stmts.some((s) => s.id === pendingFocus)) {
        setSelected(id);
        break;
      }
    }
    setPendingFocus(undefined);
  }, [built, pendingFocus]);

  const openHit = (h: Hit) => {
    if (!current || current.id !== h.route.id) setTrail([h.route.id]);
    setPendingFocus(h.stmt?.id);
    setSearchOpen(false);
    if (!h.stmt) setSelected(undefined);
    setPanel("inspector");
  };

  const openEditor = useCallback(
    (rel: string, line: number) => {
      const f = files.find((x) => x.rel === rel);
      if (f) onOpenInEditor(f.path, line);
    },
    [files, onOpenInEditor],
  );

  const sel = selected && built ? { cfg: built.cfg?.get(selected), ov: built.ov?.get(selected) } : {};
  const rootLabel = fileScope ? focusRel! : `${title} routing`;
  const groups = ["Requests", "In-dialog", "Replies"] as const;
  const noRoutes = fileScope && fileRoutes.length === 0;

  return (
    <div className={cn("flex min-h-0 flex-col", full ? "fixed inset-0 z-40 bg-bg" : "h-full")} data-flow-full={full || undefined}>
      {/* Toolbar */}
      <div className="flex flex-wrap items-center gap-2 border-b border-line bg-surface/60 px-3 py-2">
        <nav className="flex min-w-0 items-center gap-1 text-[12.5px]" aria-label="Breadcrumbs">
          <button
            onClick={() => {
              setTrail([]);
              setSelected(undefined);
            }}
            className={cn("flex items-center gap-1.5 rounded px-1.5 py-0.5", trail.length ? "text-fg-muted hover:bg-surface-3 hover:text-fg" : "font-medium text-fg")}
          >
            <MapIcon className="size-3.5" />
            <span className={cn(fileScope && "mono")}>{rootLabel}</span>
          </button>
          {trail.map((id, i) => {
            const r = model.byId.get(id);
            return (
              <span key={id} className="flex min-w-0 items-center gap-1">
                <ChevronRight className="size-3.5 shrink-0 text-fg-subtle" />
                <button
                  onClick={() => {
                    setTrail(trail.slice(0, i + 1));
                    setSelected(undefined);
                  }}
                  className={cn("mono truncate rounded px-1.5 py-0.5", i === trail.length - 1 ? "font-medium text-fg" : "text-fg-muted hover:bg-surface-3 hover:text-fg")}
                >
                  {r ? routeTitle(r) : id}
                </button>
              </span>
            );
          })}
        </nav>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {focusRel && !trail.length && (
            <Segmented<"file" | "component">
              value={scope}
              onChange={setScope}
              options={[
                { value: "file", label: "This file" },
                { value: "component", label: `All of ${title}` },
              ]}
            />
          )}
          <div className="relative">
            <label className="relative z-20 flex h-7 w-52 items-center gap-1.5 rounded-md border border-line bg-surface px-2 focus-within:border-accent">
              <Search className="size-3.5 shrink-0 text-fg-subtle" />
              <input value={query} onChange={(e) => { setQuery(e.target.value); setSearchOpen(true); }} onFocus={() => setSearchOpen(true)} onKeyDown={(e) => {
                  if (e.key !== "Escape") return;
                  e.preventDefault(); // closes the results, not full screen
                  setSearchOpen(false);
                }} placeholder="Find function, route, header…" className="min-w-0 flex-1 bg-transparent text-[12px] outline-none placeholder:text-fg-subtle" />
              {query && (
                <button onClick={() => setQuery("")} aria-label="Clear search" className="text-fg-subtle hover:text-fg">
                  <X className="size-3.5" />
                </button>
              )}
            </label>
            {searchOpen && query.trim().length >= 2 && (
              <div className="fixed inset-0 z-10" onClick={() => setSearchOpen(false)} />
            )}
            {searchOpen && query.trim().length >= 2 && (
              <div className="absolute right-0 top-8 z-20 max-h-80 w-96 overflow-y-auto rounded-lg border border-line bg-surface p-1 shadow-lg">
                {hits.length === 0 ? (
                  <p className="px-2 py-3 text-center text-[12px] text-fg-subtle">Nothing matches “{query}”.</p>
                ) : (
                  hits.slice(0, 60).map((h, i) => (
                    <button key={i} onClick={() => openHit(h)} className="flex w-full items-baseline gap-2 rounded-md px-2 py-1.5 text-left hover:bg-surface-2">
                      <span className="mono w-28 shrink-0 truncate text-[11px] text-accent">{h.route.kind === "request_route" ? "request_route" : h.route.name}</span>
                      <span className="mono min-w-0 flex-1 truncate text-[11.5px] text-fg">{h.text}</span>
                      <span className="mono shrink-0 text-[10.5px] text-fg-subtle">:{h.stmt?.line ?? h.route.line}</span>
                    </button>
                  ))
                )}
                {hits.length > 60 && <p className="px-2 py-1 text-[11px] text-fg-subtle">{hits.length - 60} more; refine the search.</p>}
              </div>
            )}
          </div>
          <label className="flex h-7 items-center gap-1.5 rounded-md border border-line bg-surface pl-2 text-[12px]" title="Follow a request: highlight the branches this kind of message takes">
            <Footprints className={cn("size-3.5", scenario ? "text-accent" : "text-fg-subtle")} />
            <select value={scenarioId} onChange={(e) => setScenarioId(e.target.value)} className="h-full max-w-56 cursor-pointer bg-transparent pr-1 text-[12px] outline-none">
              <option value="">Follow a request…</option>
              {groups.map((g) => (
                <optgroup key={g} label={g}>
                  {SCENARIOS.filter((s) => s.group === g).map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.label}
                    </option>
                  ))}
                </optgroup>
              ))}
            </select>
          </label>
          <ViewOptions showInactive={showInactive} setShowInactive={setShowInactive} showLogs={showLogs} setShowLogs={setShowLogs} />
          <Button variant={panel === "defines" ? "secondary" : "ghost"} size="sm" onClick={() => setPanel(panel === "defines" ? "inspector" : "defines")} title="Defines: which #!ifdef switches are on">
            <ListTree className="size-3.5" /> Defines
          </Button>
          <a
            href="/docs/operations/routing-flow"
            target="_blank"
            rel="noreferrer"
            title="How to read the routing flow (opens the documentation)"
            aria-label="Routing flow documentation"
            className={iconBtn}
          >
            <BookOpen className="size-3.5" />
          </a>
          <Segmented<Dir>
            value={dir}
            onChange={setDir}
            options={[
              { value: "LR", label: <><ArrowRight className="size-3.5" aria-hidden /><span className="sr-only">Left to right</span></>, title: "Lay out left to right" },
              { value: "TB", label: <><ArrowDown className="size-3.5" aria-hidden /><span className="sr-only">Top to bottom</span></>, title: "Lay out top to bottom" },
            ]}
          />
          <button
            type="button"
            onClick={() => (full ? exitFull() : enterFull())}
            className={iconBtn}
            title={full ? "Exit full screen (Esc)" : "Full screen"}
            aria-label={full ? "Exit full screen" : "Full screen"}
            aria-pressed={full}
          >
            {full ? <Minimize2 className="size-3.5" /> : <Maximize2 className="size-3.5" />}
          </button>
          {setSource && (
            <Segmented<Source>
              value={source}
              onChange={setSource}
              options={[
                { value: "draft", label: "Draft", title: "The files as they will be applied" },
                { value: "live", label: "Live", title: "The files Kamailio runs now" },
              ]}
            />
          )}
        </div>
      </div>

      {followRes && (
        <FollowBar
          res={followRes}
          onRoute={(id) => drill(id)}
          onClear={() => setScenarioId("")}
          currentId={current?.id}
        />
      )}

      <div className="relative flex min-h-0 flex-1">
        <div className="relative min-w-0 flex-1">
          {noRoutes && !current ? (
            <Empty icon={<GitFork className="size-6" />} title="No routing blocks in this file">
              <span className="block">
                <span className="mono">{focusRel}</span> holds settings and defines, not routing logic. Its #!define switches still shape the flow; see Defines.
              </span>
              <span className="mt-3 flex justify-center gap-2">
                <Button size="sm" variant="secondary" onClick={() => setScope("component")}>
                  Show all of {title}
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setPanel("defines")}>
                  <ListTree className="size-3.5" /> Defines
                </Button>
              </span>
            </Empty>
          ) : view && built ? (
            <ReactFlow<VNode>
              key={`${current?.id ?? `ov:${fileScope}:${showInactive}`}:${dir}`}
              className={cn("fx-canvas", (!laid || shown !== laid.built) && "fx-pending")}
              data-layout-ms={laid?.res.ms}
              nodes={view.nodes}
              edges={view.edges}
              nodeTypes={nodeTypes}
              edgeTypes={edgeTypes}
              forceColorMode={theme}
              panOnScroll
              zoomOnScroll={false}
              // Double-click opens a route; d3-zoom would swallow it on the
              // (non-draggable, so pannable) nodes.
              zoomOnDoubleClick={false}
              zoomOnPinch
              zoomActivationKeyCode={["Meta", "Control"]}
              minZoom={0.08}
              maxZoom={2}
              nodesDraggable={false}
              nodesConnectable={false}
              elementsSelectable={false}
              proOptions={{ hideAttribution: true }}
              onNodeClick={(_, n) => {
                setSelected(n.id);
                setPinEdge(undefined);
                setPanel("inspector");
              }}
              onEdgeMouseEnter={(_, e) => setHoverEdge(e.id)}
              onEdgeMouseLeave={() => setHoverEdge(undefined)}
              onEdgeClick={(_, e) => setPinEdge((p) => (p === e.id ? undefined : e.id))}
              onNodeDoubleClick={(_, n) => {
                const ov = built.ov?.get(n.id);
                if (ov?.route) drill(ov.route.id);
                const c = built.cfg?.get(n.id);
                if (c?.target && model.byId.has(c.target)) drill(c.target);
              }}
              onNodeMouseEnter={(_, n) => setHover(n.id)}
              onNodeMouseLeave={() => setHover(undefined)}
              onNodesChange={onNodesChange}
              onPaneClick={() => {
                setSelected(undefined);
                setPinEdge(undefined);
              }}
            >
              <Markers />
              <FitView token={laid?.built} ids={laid?.initial} maxZoom={dir === "LR" ? 0.9 : 1} full={full} onShown={setShown} />
              <Background variant={BackgroundVariant.Dots} gap={18} size={1} color="var(--color-line)" />
              <Controls showInteractive={false} position="bottom-right" />
              <MiniMap pannable zoomable position="top-right" nodeColor={(n) => miniColor(n as VNode)} nodeStrokeWidth={0} nodeBorderRadius={6} style={{ width: 150, height: 100 }} />
              <FocusSelected id={selected} />
              <Panel position="bottom-left">
                <div ref={legendRef} className={cn(!legend && "pointer-events-none invisible absolute bottom-0 left-0")}>
                  <Legend mode={current ? "route" : "overview"} follow={!!followRes} onClose={() => setLegend(false)} />
                </div>
                {!legend && (
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={() => setLegend(true)}
                    title={legendPref ? "Folded away so it doesn't cover the flow" : undefined}
                  >
                    <Info className="size-3.5" /> Legend
                  </Button>
                )}
              </Panel>
            </ReactFlow>
          ) : (
            <Empty icon={<GitFork className="size-6" />} title="Nothing to draw">
              No route blocks were found in these scripts.
            </Empty>
          )}
          {/* While ELK lays the flow out (in its worker), or if it fails. */}
          {view &&
            built &&
            !(noRoutes && !current) &&
            (layoutError ? (
              <div className="absolute inset-0 grid place-items-center p-4">
                <ErrorBox error={layoutError} />
              </div>
            ) : (
              (!laid || shown !== laid.built) && (
                <div className="pointer-events-none absolute inset-0 grid place-items-center" role="status" aria-label="Laying out the flow">
                  <Spinner />
                </div>
              )
            ))}
        </div>
        {panel !== "none" && (
          <SidePanel
            side="right"
            label={panel === "defines" ? "defines panel" : "details panel"}
            storageKey="easyims.flow.panel"
            defaultWidth={400}
            min={280}
            maxFraction={0.7}
            rail={{ text: "Details" }}
            className="border-l border-line bg-surface/60"
          >
            {panel === "defines" ? (
              <DefinesPanel defines={model.defines} onOpen={openEditor} onClose={() => setPanel("inspector")} />
            ) : (
              <Inspector
                component={component}
                model={model}
                texts={texts}
                cfg={sel.cfg}
                ov={sel.ov}
                route={current}
                follow={followRes}
                onOpen={openEditor}
                onDrill={drill}
                onClose={() => (selected ? setSelected(undefined) : setPanel("none"))}
              />
            )}
          </SidePanel>
        )}
        {panel === "none" && (
          <button onClick={() => setPanel("inspector")} className="absolute right-3 top-[124px] z-10 rounded-md border border-line bg-surface px-2 py-1 text-[12px] text-fg-muted shadow-xs hover:text-fg">
            Show explanations
          </button>
        )}
      </div>
      {model.unparsed.length > 0 && (
        <div className="border-t border-line bg-warn-soft/40 px-3 py-1 text-[11.5px] text-warn">
          {model.unparsed.length} statement{model.unparsed.length === 1 ? "" : "s"} couldn't be read as flow and {model.unparsed.length === 1 ? "is" : "are"} shown as “not understood”. The scripts themselves are unaffected.
        </div>
      )}
    </div>
  );
}

function miniColor(n: VNode) {
  const t = n.data.tone;
  if (n.data.follow === "path") return "var(--color-accent)";
  return t === "neutral" ? "var(--color-line-strong)" : `var(--color-${t})`;
}

/** FocusSelected pans to the selected node when it's off screen (e.g. after a search). */
function FocusSelected({ id }: { id?: string }) {
  const rf = useReactFlow();
  useEffect(() => {
    if (!id) return;
    // After the double-click interval: a double-click opens the route instead.
    const t = window.setTimeout(() => {
      const n = rf.getNode(id);
      if (!n) return;
      const { x, y, zoom } = rf.getViewport();
      const el = document.querySelector(".fx-canvas") as HTMLElement | null;
      const w = el?.clientWidth ?? 800;
      const h = el?.clientHeight ?? 600;
      const nw0 = n.measured?.width ?? 200;
      const nh0 = n.measured?.height ?? 60;
      const sx = n.position.x * zoom + x;
      const sy = n.position.y * zoom + y;
      if (sx < 0 || sy < 0 || sx + nw0 * zoom > w || sy + nh0 * zoom > h || zoom < 0.45) {
        rf.setCenter(n.position.x + nw0 / 2, n.position.y + nh0 / 2, { zoom: Math.max(zoom, 0.85), duration: 350 });
      }
    }, 280);
    return () => window.clearTimeout(t);
  }, [id, rf]);
  return null;
}

const LEGEND_KEY = "easyims.flow.legend";

/** legendCovers says whether the legend's box overlaps a node of its flow. */
function legendCovers(el: HTMLElement | null): boolean {
  const flow = el?.closest(".react-flow");
  if (!el || !flow) return false;
  const r = el.getBoundingClientRect();
  if (!r.width) return false;
  for (const n of flow.querySelectorAll(".react-flow__node")) {
    const b = n.getBoundingClientRect();
    if (b.right > r.left && b.left < r.right && b.bottom > r.top && b.top < r.bottom) return true;
  }
  return false;
}

/** FitView frames the first nodes of a new layout, and again on entering or leaving full screen and on resizes there. */
function FitView({ token, ids, maxZoom, full, onShown }: { token?: object; ids?: string[]; maxZoom: number; full: boolean; onShown: (t: object) => void }) {
  const rf = useReactFlow();
  const idsRef = useRef(ids);
  idsRef.current = ids;
  const fit = useCallback(async () => {
    const list = idsRef.current;
    if (list?.length) await rf.fitView({ nodes: list.map((id) => ({ id })), padding: 0.08, maxZoom, duration: 0 });
  }, [rf, maxZoom]);
  useEffect(() => {
    if (!token) return;
    // After React Flow has the new positions; the canvas shows once framed.
    const f = requestAnimationFrame(() => void fit().finally(() => onShown(token)));
    return () => cancelAnimationFrame(f);
  }, [token, fit, onShown]);
  const first = useRef(true);
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    const t = window.setTimeout(() => void fit(), 180);
    return () => window.clearTimeout(t);
  }, [full, fit]);
  useEffect(() => {
    if (!full) return;
    let t = 0;
    const onResize = () => {
      window.clearTimeout(t);
      t = window.setTimeout(() => void fit(), 150);
    };
    window.addEventListener("resize", onResize);
    return () => {
      window.removeEventListener("resize", onResize);
      window.clearTimeout(t);
    };
  }, [full, fit]);
  return null;
}

function ViewOptions({ showInactive, setShowInactive, showLogs, setShowLogs }: { showInactive: boolean; setShowInactive: (v: boolean) => void; showLogs: boolean; setShowLogs: (v: boolean) => void }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="relative">
      <Button variant={showInactive || showLogs ? "secondary" : "ghost"} size="sm" onClick={() => setOpen(!open)}>
        <SlidersHorizontal className="size-3.5" /> View
        {(showInactive || showLogs) && <Badge tone="accent" className="px-1.5 py-0 text-[10px]">{Number(showInactive) + Number(showLogs)}</Badge>}
      </Button>
      {open && (
        <>
          <div className="fixed inset-0 z-20" onClick={() => setOpen(false)} />
          <div className="absolute right-0 top-8 z-30 w-72 space-y-3 rounded-lg border border-line bg-surface p-3 shadow-lg">
            <label className="flex items-start gap-3">
              <Switch checked={showInactive} onCheckedChange={setShowInactive} />
              <span className="text-[12px] leading-snug">
                <span className="block font-medium text-fg">Inactive #!ifdef branches</span>
                <span className="text-fg-muted">Draw the code this site's defines switch off, greyed out. Collapsed to one block when off.</span>
              </span>
            </label>
            <label className="flex items-start gap-3">
              <Switch checked={showLogs} onCheckedChange={setShowLogs} />
              <span className="text-[12px] leading-snug">
                <span className="block font-medium text-fg">Logging steps</span>
                <span className="text-fg-muted">Show xlog/xnotice lines among the steps.</span>
              </span>
            </label>
          </div>
        </>
      )}
    </div>
  );
}

function FollowBar({ res, onRoute, onClear, currentId }: { res: ReturnType<typeof runFollow>; onRoute: (id: string) => void; onClear: () => void; currentId?: string }) {
  const path = res.steps.filter((s) => s.kind === "route" && s.mark === "path");
  const seen = new Set<string>();
  const chips = path.filter((s) => {
    const k = `${s.text}`;
    if (seen.has(k)) return false;
    seen.add(k);
    return true;
  });
  const maybe = [...res.routes.entries()].filter(([, m]) => m === "maybe").length;
  const idOf = (s: (typeof chips)[number]) => {
    for (const [id] of res.routes) if (id.endsWith(`:${s.text}`) || (s.text === "request_route" && id === "request_route:")) return id;
    return undefined;
  };
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-line bg-accent-soft/40 px-3 py-1.5">
      <span className="flex items-center gap-1.5 text-[12px] font-medium text-fg">
        <Footprints className="size-3.5 text-accent" /> {res.scenario.label}
      </span>
      <span className="text-[12px] text-fg-muted">
        Likely outcome: <span className="font-medium text-fg">{res.outcome}</span>
      </span>
      <div className="flex min-w-0 flex-wrap items-center gap-1">
        {chips.slice(0, 14).map((s, i) => {
          const id = idOf(s);
          return (
            <span key={i} className="flex items-center gap-1">
              {i > 0 && <ChevronRight className="size-3 text-fg-subtle" />}
              <button
                onClick={() => id && onRoute(id)}
                className={cn("mono rounded border px-1.5 text-[11px] leading-5", id === currentId ? "border-accent bg-accent text-accent-fg" : "border-accent/40 bg-surface text-accent hover:bg-accent-soft")}
              >
                {s.text}
              </button>
            </span>
          );
        })}
        {chips.length > 14 && <span className="text-[11px] text-fg-subtle">+{chips.length - 14}</span>}
      </div>
      <span className="ml-auto flex items-center gap-2">
        {maybe > 0 && (
          <Tip content="Routes reached only on branches whose condition can't be decided from the message type (dashed outline).">
            <span className="text-[11.5px] text-fg-subtle">{maybe} more possibly reached</span>
          </Tip>
        )}
        <Tip content="Assumes the phone is registered, no application server is involved, and the first transmission (no retransmission). Checks that depend on run-time data stay neutral.">
          <Info className="size-3.5 text-fg-subtle" />
        </Tip>
        <button onClick={onClear} className="rounded p-0.5 text-fg-subtle hover:bg-surface-3 hover:text-fg" aria-label="Stop following">
          <X className="size-3.5" />
        </button>
      </span>
    </div>
  );
}

