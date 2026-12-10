import * as React from "react";
import { useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  BookOpen,
  ChevronRight,
  Code2,
  ExternalLink,
  FileText,
  Info,
  Lock,
  Plus,
  Search,
  Wand2,
} from "lucide-react";
import type {
  CatalogEntry,
  Change,
  FileCatalog,
  ModuleState,
  Setting,
  UnsetItem,
} from "@/lib/api";
import { cn } from "@/lib/utils";
import {
  Badge,
  Button,
  Empty,
  Input,
  Segmented,
  Select,
  Switch,
  Tip,
} from "@/components/ui";

export type SettingChange = Change;

/** Catalog documentation of a project, by catalog key. */
export type CatalogDocsMap = Map<string, CatalogEntry>;

type Row =
  | { type: "set"; id: string; s: Setting; doc?: CatalogEntry }
  | { type: "unset"; id: string; item: UnsetItem; doc?: CatalogEntry };

type Group = {
  id: string;
  title: string;
  rank: number;
  module?: string;
  set: Row[];
  unset: Row[];
};

type Filter = "all" | "set" | "unset" | "changed";

const groupRanks: Record<string, number> = {
  "Script switches": 0,
  "Script values": 1,
  "Script constants": 2,
  Defines: 3,
  Substitutions: 4,
  "Core parameters": 10,
  "DNS parameters": 11,
  "TCP parameters": 12,
  "TLS parameters": 13,
  "SCTP parameters": 14,
  "UDP parameters": 15,
  "Blocklist parameters": 16,
  "Real-time parameters": 17,
  "Custom global parameters": 18,
};

const kindOf = (key: string) => key.slice(0, key.indexOf(":"));
const nameOf = (key: string) => key.slice(key.lastIndexOf(":") + 1);
const baseName = (p: string) => p.slice(p.lastIndexOf("/") + 1);

function groupFor(
  kind: string,
  name: string,
  section: string | undefined,
  doc: CatalogEntry | undefined,
): Omit<Group, "set" | "unset"> {
  if (kind === "modparam" || kind === "loadmodule") {
    const m = kind === "loadmodule" ? baseName(name) : (section ?? "");
    return { id: `module:${m}`, title: m, rank: 30, module: m };
  }
  let title = doc?.group;
  if (!title) {
    if (kind === "define") title = "Defines";
    else if (kind.startsWith("subst")) title = "Substitutions";
    else if (kind === "core") title = "Core parameters";
    else if (kind === "yaml") title = section || "Top level";
    else if (kind === "ini") title = section ? `[${section}]` : "Global";
    else title = kind;
  }
  return { id: `${kind === "yaml" || kind === "ini" ? "s" : "k"}:${title}`, title, rank: groupRanks[title] ?? 40 };
}

function summary(desc?: string) {
  if (!desc) return "";
  const first = desc.split("\n")[0];
  const m = first.match(/^(.{20,220}?[.!?])(\s|$)/);
  const s = m ? m[1] : first;
  return s.length > 220 ? s.slice(0, 217) + "…" : s;
}

function defaultLabel(doc?: CatalogEntry) {
  if (!doc) return "";
  const d = doc.default_text || doc.default || "";
  if (d && doc.unit && /^-?\d+(\.\d+)?$/.test(d)) return `${d} ${doc.unit}`;
  return d;
}

function matches(q: string, ...parts: (string | undefined)[]) {
  return parts.some((p) => p && p.toLowerCase().includes(q));
}

const intRe = /^-?(0x[0-9a-f]+|\d+)$/i;

/* ---------- Help panel ---------- */

function DocText({ text }: { text: string }) {
  const blocks = text.split("\n\n");
  return (
    <div className="space-y-2">
      {blocks.map((b, i) => {
        const lines = b.split("\n");
        if (lines.every((l) => l.startsWith("    ") || !l.trim())) {
          return (
            <pre
              key={i}
              className="mono overflow-x-auto rounded-md bg-surface-3 px-2.5 py-1.5 text-[11.5px] text-fg"
            >
              {lines.map((l) => l.slice(4)).join("\n")}
            </pre>
          );
        }
        return (
          <p key={i} className="whitespace-pre-wrap">
            {b}
          </p>
        );
      })}
    </div>
  );
}

function HelpPanel({
  doc,
  projectTitle,
  setting,
}: {
  doc?: CatalogEntry;
  projectTitle?: string;
  setting?: Setting;
}) {
  if (!doc) {
    return (
      <div className="text-[12.5px] text-fg-muted">
        {setting?.kind === "modparam" ? (
          <>
            <span className="mono">{setting.name}</span> is not a parameter of
            the <span className="mono">{setting.section}</span> module in{" "}
            {projectTitle ?? "this version"}: neither its documentation nor its
            source exports it. Kamailio refuses to start when an unknown module
            parameter is enabled.
          </>
        ) : (
          <>No documentation for this setting in {projectTitle ?? "the settings catalog"}.</>
        )}
      </div>
    );
  }
  const def = defaultLabel(doc);
  return (
    <div className="grid gap-3 text-[12.5px] leading-relaxed text-fg-muted md:grid-cols-[1fr_260px]">
      <div className="min-w-0">
        {doc.description ? (
          <DocText text={doc.description} />
        ) : (
          <p>No description upstream.</p>
        )}
        {doc.example && (
          <div className="mt-2">
            <div className="mb-1 text-[11px] font-medium uppercase tracking-wide text-fg-subtle">
              Example
            </div>
            <pre className="mono overflow-x-auto rounded-md bg-surface-3 px-2.5 py-1.5 text-[11.5px] text-fg">
              {doc.example}
            </pre>
          </div>
        )}
      </div>
      <dl className="grid h-fit grid-cols-[88px_1fr] gap-x-2 gap-y-1 text-[12px]">
        <dt className="text-fg-subtle">Type</dt>
        <dd className="mono text-fg">
          {doc.type}
          {doc.multi ? " (repeatable)" : ""}
        </dd>
        <dt className="text-fg-subtle">Default</dt>
        <dd className="mono break-words text-fg">{def || "none"}</dd>
        {doc.values && doc.values.length > 0 && (
          <>
            <dt className="text-fg-subtle">Values</dt>
            <dd className="mono break-words text-fg">{doc.values.join(", ")}</dd>
          </>
        )}
        {doc.unit && (
          <>
            <dt className="text-fg-subtle">Unit</dt>
            <dd className="mono text-fg">{doc.unit}</dd>
          </>
        )}
        {doc.shipped && (
          <>
            <dt className="text-fg-subtle">EasyIMS</dt>
            <dd className="mono break-words text-fg">{doc.shipped}</dd>
          </>
        )}
        <dt className="text-fg-subtle">On apply</dt>
        <dd className="text-fg">
          {doc.impact === "reload" ? "Service reloads" : doc.impact === "none" ? "No restart" : "Service restarts"}
        </dd>
        {doc.aliases && doc.aliases.length > 0 && (
          <>
            <dt className="text-fg-subtle">Also named</dt>
            <dd className="mono text-fg">{doc.aliases.join(", ")}</dd>
          </>
        )}
        <dt className="text-fg-subtle">Source</dt>
        <dd className="text-fg">
          {doc.url ? (
            <a
              href={doc.url}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1 text-accent hover:underline"
            >
              {doc.source || "Documentation"} <ExternalLink className="size-3" />
            </a>
          ) : (
            doc.source || "—"
          )}
        </dd>
      </dl>
    </div>
  );
}

/* ---------- Value editors ---------- */

function boolPair(v: string): [string, string] {
  const pairs: Record<string, [string, string]> = {
    yes: ["yes", "no"],
    no: ["yes", "no"],
    on: ["on", "off"],
    off: ["on", "off"],
    true: ["true", "false"],
    false: ["true", "false"],
    "1": ["1", "0"],
    "0": ["1", "0"],
  };
  return pairs[v.toLowerCase()] ?? ["true", "false"];
}

function OnOff({
  value,
  pair,
  disabled,
  onChange,
}: {
  value: string;
  pair: [string, string];
  disabled: boolean;
  onChange: (v: string) => void;
}) {
  const on = value.toLowerCase() === pair[0];
  const label = (v: string) => (v === "1" ? "on" : v === "0" ? "off" : v);
  return (
    <Segmented
      value={on ? pair[0] : pair[1]}
      onChange={onChange}
      options={[
        { value: pair[0], label: label(pair[0]), disabled },
        { value: pair[1], label: label(pair[1]), disabled },
      ]}
    />
  );
}

/** editorKind picks the control for a value. */
function editorKind(type: string, value: string, doc?: CatalogEntry) {
  if (type === "flag") return "flag";
  if (doc?.type === "enum" && doc.values?.length) return "enum";
  if (type === "bool") return "bool";
  if (doc?.type === "bool" && (value === "0" || value === "1" || value === "")) return "bool01";
  if (type === "int" || (doc?.type === "int" && type !== "raw")) return "int";
  return "text";
}

function ValueEditor({
  s,
  doc,
  disabled,
  onCommit,
}: {
  s: Setting;
  doc?: CatalogEntry;
  disabled: boolean;
  onCommit: (v: string) => void;
}) {
  const [v, setV] = useState(s.value);
  useEffect(() => setV(s.value), [s.value]);
  const kind = editorKind(s.type, s.value, doc);

  if (s.secret) {
    return (
      <Tip content="Stored encrypted. Change it under Secrets; it's inserted only when the file is written.">
        <span className="inline-flex h-7.5 items-center gap-1.5 rounded-md border border-warn/30 bg-warn-soft px-2 text-[12px] text-warn">
          <Lock className="size-3" /> secret
        </span>
      </Tip>
    );
  }
  if (kind === "flag") {
    return (
      <span className="text-[12px] text-fg-subtle">
        {s.kind === "loadmodule" ? <span className="mono">{s.value}</span> : "defined"}
      </span>
    );
  }
  if (kind === "bool" || kind === "bool01") {
    return (
      <OnOff
        value={v}
        pair={kind === "bool01" ? ["1", "0"] : boolPair(v)}
        disabled={disabled}
        onChange={(nv) => {
          setV(nv);
          if (nv !== s.value) onCommit(nv);
        }}
      />
    );
  }
  if (kind === "enum") {
    const values = doc!.values!;
    const known = values.some((x) => x === s.value);
    return (
      <Select
        value={v}
        disabled={disabled}
        onChange={(e) => {
          setV(e.target.value);
          onCommit(e.target.value);
        }}
        className="h-7.5 w-48"
      >
        {!known && <option value={s.value}>{s.value || "(empty)"}</option>}
        {values.map((x) => (
          <option key={x} value={x}>
            {x}
          </option>
        ))}
      </Select>
    );
  }
  const bad = kind === "int" && v !== s.value && !intRe.test(v.trim());
  const commit = () => {
    if (v !== s.value && !bad) onCommit(kind === "int" ? v.trim() : v);
  };
  return (
    <div className="flex min-w-0 items-center gap-1.5">
      <Input
        value={v}
        disabled={disabled}
        inputMode={kind === "int" ? "numeric" : undefined}
        onChange={(e) => setV(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => {
          if (e.key === "Enter") commit();
          if (e.key === "Escape") setV(s.value);
        }}
        aria-invalid={bad || undefined}
        className={cn(
          "mono h-7.5 text-[12.5px]",
          kind === "int" ? "w-36" : "w-full",
          s.type === "raw" && "text-info",
          bad && "border-err focus-visible:ring-err/30",
        )}
        spellCheck={false}
      />
      {kind === "int" && doc?.unit && (
        <span className="shrink-0 text-[12px] text-fg-subtle">{doc.unit}</span>
      )}
    </div>
  );
}

/** AddEditor collects the value of a setting the file doesn't have yet. */
function AddEditor({
  doc,
  onAdd,
  onCancel,
}: {
  doc: CatalogEntry;
  onAdd: (value: string) => void;
  onCancel: () => void;
}) {
  const coreBool = doc.kind === "core" || doc.kind === "yaml" || doc.kind === "ini";
  const pair: [string, string] =
    doc.type === "bool"
      ? coreBool
        ? boolPair(doc.default || (doc.kind === "core" ? "yes" : "true"))
        : ["1", "0"]
      : ["1", "0"];
  const initial =
    doc.type === "bool"
      ? pair.includes(doc.default ?? "") ? doc.default! : pair[0]
      : doc.type === "enum" && doc.values?.length
        ? (doc.default && doc.values.includes(doc.default) ? doc.default : doc.values[0])
        : (doc.default ?? "");
  const [v, setV] = useState(initial);
  const bad = doc.type === "int" && !intRe.test(v.trim());
  const submit = () => !bad && onAdd(doc.type === "int" ? v.trim() : v);
  return (
    <div className="flex min-w-0 items-center gap-1.5">
      {doc.type === "bool" ? (
        <OnOff value={v} pair={pair} disabled={false} onChange={setV} />
      ) : doc.type === "enum" && doc.values?.length ? (
        <Select value={v} onChange={(e) => setV(e.target.value)} className="h-7.5 w-48">
          {doc.values.map((x) => (
            <option key={x} value={x}>
              {x}
            </option>
          ))}
        </Select>
      ) : (
        <>
          <Input
            autoFocus
            value={v}
            onChange={(e) => setV(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") submit();
              if (e.key === "Escape") onCancel();
            }}
            placeholder={doc.example ? `e.g. ${doc.example.split("\n")[0]}` : undefined}
            aria-invalid={bad || undefined}
            inputMode={doc.type === "int" ? "numeric" : undefined}
            className={cn(
              "mono h-7.5 text-[12.5px]",
              doc.type === "int" ? "w-36" : "w-full",
              bad && v !== "" && "border-err",
            )}
            spellCheck={false}
          />
          {doc.type === "int" && doc.unit && (
            <span className="shrink-0 text-[12px] text-fg-subtle">{doc.unit}</span>
          )}
        </>
      )}
      <Button size="sm" variant="primary" onClick={submit} disabled={bad}>
        Add
      </Button>
      <Button size="sm" variant="ghost" onClick={onCancel}>
        Cancel
      </Button>
    </div>
  );
}

/* ---------- Rows ---------- */

function ManagedBadge() {
  return (
    <Tip content="Projected from the IMS setup wizard. You can change it here, but running the wizard again writes the wizard's value back.">
      <Badge tone="info" className="px-1.5 py-0 text-[10.5px]">
        <Wand2 className="size-2.5" /> wizard
      </Badge>
    </Tip>
  );
}

function ConditionChips({ condition }: { condition?: string[] | null }) {
  return (
    <>
      {condition?.map((c) => (
        <Tip
          key={c}
          content={
            c.startsWith("!")
              ? `Only used when ${c.slice(1)} is not defined`
              : `Only used when ${c} is defined`
          }
        >
          <span className="mono rounded bg-surface-3 px-1 text-[10.5px] text-fg-subtle">{c}</span>
        </Tip>
      ))}
    </>
  );
}

const rowGrid =
  "grid grid-cols-[34px_minmax(180px,320px)_1fr_auto] items-center gap-3 px-4 py-1.5";

function RowActions({
  doc,
  open,
  onToggle,
  children,
}: {
  doc?: CatalogEntry;
  open: boolean;
  onToggle: () => void;
  children?: React.ReactNode;
}) {
  return (
    <div className="flex items-center gap-0.5">
      {children}
      <button
        onClick={onToggle}
        className={cn(
          "rounded p-1 text-fg-subtle hover:bg-surface-3 hover:text-fg",
          open && "bg-surface-3 text-fg",
        )}
        title={open ? "Hide help" : "Show help"}
        aria-expanded={open}
      >
        <Info className="size-3.5" />
      </button>
      {doc?.url ? (
        <a
          href={doc.url}
          target="_blank"
          rel="noreferrer"
          className="rounded p-1 text-fg-subtle hover:bg-surface-3 hover:text-accent"
          title="Open the upstream documentation"
        >
          <ExternalLink className="size-3.5" />
        </a>
      ) : (
        <span className="w-[22px]" />
      )}
    </div>
  );
}

function SetRow({
  row,
  canEdit,
  open,
  onToggle,
  onChange,
  onJumpToLine,
  projectTitle,
  docsReady,
  moduleKnown,
}: {
  row: Extract<Row, { type: "set" }>;
  canEdit: boolean;
  open: boolean;
  onToggle: () => void;
  onChange: (c: SettingChange) => void;
  onJumpToLine: (line: number) => void;
  projectTitle?: string;
  docsReady: boolean;
  moduleKnown: boolean;
}) {
  const { s, doc } = row;
  const unknown = docsReady && !doc && s.kind === "modparam" && moduleKnown;
  const def = defaultLabel(doc);
  const isDefault = !!doc?.default && s.value === doc.default;
  const name = s.kind === "loadmodule" ? `loadmodule ${baseName(s.name)}` : s.name;
  return (
    <div className={cn(s.changed && "bg-warn-soft/40", open && "bg-surface-2/60")}>
      <div className={cn(rowGrid, "hover:bg-surface-2/60", !s.enabled && "opacity-60")}>
        <div className="flex justify-center">
          {s.kind === "yaml" ? null : (
            <Switch
              checked={s.enabled}
              disabled={!canEdit}
              label={s.enabled ? `Disable ${s.name}` : `Enable ${s.name}`}
              onCheckedChange={(en) => onChange({ key: s.key, value: s.value, enabled: en })}
            />
          )}
        </div>
        <div className="min-w-0">
          <div className="flex items-center gap-1.5">
            <button
              onClick={onToggle}
              className="mono truncate text-left text-[12.5px] text-fg hover:text-accent"
              title={doc?.description ? summary(doc.description) : s.name}
            >
              {name}
            </button>
            {s.new && <Badge tone="accent" className="px-1.5 py-0 text-[10.5px]">new</Badge>}
            {s.managed && <ManagedBadge />}
            {s.changed && (
              <Tip content="Applying this draft restarts the service.">
                <Badge tone="warn" className="px-1.5 py-0 text-[10.5px]">restart</Badge>
              </Tip>
            )}
            {unknown && (
              <Tip content={`Not a parameter of the ${s.section} module in ${projectTitle}. Kamailio refuses to start with it enabled.`}>
                <AlertTriangle className="size-3.5 shrink-0 text-warn" />
              </Tip>
            )}
          </div>
          <div className="mt-0.5 flex min-w-0 items-center gap-1">
            <ConditionChips condition={s.condition} />
            {s.comment ? (
              <span className="truncate text-[11.5px] text-fg-subtle" title={s.comment}>
                {s.comment.replace(/^(\/\/|#)\s*/, "")}
              </span>
            ) : (
              doc?.description && (
                <span className="truncate text-[11.5px] text-fg-subtle">{summary(doc.description)}</span>
              )
            )}
          </div>
        </div>
        <div className="flex min-w-0 items-center gap-2">
          <div className="min-w-0 flex-1">
            <ValueEditor
              s={s}
              doc={doc}
              disabled={!canEdit || !s.enabled}
              onCommit={(v) => onChange({ key: s.key, value: v, enabled: s.enabled })}
            />
          </div>
          {def && s.type !== "flag" && !s.secret && (
            <span
              className={cn("max-w-48 shrink-0 truncate text-[11px]", isDefault ? "text-ok" : "text-fg-subtle")}
              title={`Default: ${def}`}
            >
              {isDefault ? "default" : `default ${def}`}
            </span>
          )}
        </div>
        <RowActions doc={doc} open={open} onToggle={onToggle}>
          <button
            onClick={() => onJumpToLine(s.line)}
            className="mono rounded px-1.5 py-0.5 text-[11px] text-fg-subtle hover:bg-surface-3 hover:text-accent"
            title="Show in Advanced mode"
          >
            L{s.line}
          </button>
        </RowActions>
      </div>
      {open && (
        <div className="border-t border-line/60 px-4 py-3 pl-[62px]">
          <HelpPanel doc={doc} projectTitle={projectTitle} setting={s} />
        </div>
      )}
    </div>
  );
}

function UnsetRow({
  row,
  canEdit,
  open,
  onToggle,
  onChange,
  onOpenFile,
  projectTitle,
}: {
  row: Extract<Row, { type: "unset" }>;
  canEdit: boolean;
  open: boolean;
  onToggle: () => void;
  onChange: (c: SettingChange) => void;
  onOpenFile?: (path: string) => void;
  projectTitle?: string;
}) {
  const { item, doc } = row;
  const [adding, setAdding] = useState(false);
  const name = doc?.name ?? nameOf(item.key);
  const def = defaultLabel(doc);
  const add = (value: string) => {
    onChange({ key: item.key, value, enabled: true, create: true });
    setAdding(false);
  };
  return (
    <div className={cn(open && "bg-surface-2/60")}>
      <div className={cn(rowGrid, "hover:bg-surface-2/60")}>
        <div className="flex justify-center">
          <span className="size-1.5 rounded-full border border-fg-subtle/60" aria-hidden />
        </div>
        <div className="min-w-0">
          <div className="flex items-center gap-1.5">
            <button
              onClick={onToggle}
              className="mono truncate text-left text-[12.5px] text-fg-muted hover:text-accent"
              title={doc?.description ? summary(doc.description) : name}
            >
              {name}
            </button>
            {item.managed && <ManagedBadge />}
          </div>
          {doc?.description && (
            <div className="mt-0.5 truncate text-[11.5px] text-fg-subtle">{summary(doc.description)}</div>
          )}
        </div>
        <div className="min-w-0">
          {adding && doc ? (
            doc.type === "flag" ? null : (
              <AddEditor doc={doc} onAdd={add} onCancel={() => setAdding(false)} />
            )
          ) : item.set_in ? (
            <span className="text-[12px] text-fg-subtle">
              set in{" "}
              <button
                onClick={() => onOpenFile?.(item.set_in!)}
                className="mono text-accent hover:underline"
              >
                {baseName(item.set_in)}
              </button>
            </span>
          ) : (
            <span className="text-[12px] text-fg-subtle">
              not set
              {doc?.type === "flag" ? (
                <> · not defined</>
              ) : def ? (
                <>
                  {" · default "}
                  <span className="mono text-fg-muted">{def}</span>
                </>
              ) : null}
            </span>
          )}
        </div>
        <RowActions doc={doc} open={open} onToggle={onToggle}>
          {item.addable && canEdit && doc && !adding ? (
            <Button
              size="sm"
              variant="ghost"
              className="h-6 px-1.5 text-[11.5px]"
              onClick={() => (doc.type === "flag" ? add("") : setAdding(true))}
              title={doc.type === "flag" ? `Define ${name}` : `Add ${name} to this file`}
            >
              <Plus className="size-3" /> {doc.type === "flag" ? "Define" : "Set"}
            </Button>
          ) : (
            !item.addable &&
            item.reason && (
              <Tip content={item.reason}>
                <span className="px-1 text-[11px] text-fg-subtle">read only</span>
              </Tip>
            )
          )}
        </RowActions>
      </div>
      {open && (
        <div className="border-t border-line/60 px-4 py-3 pl-[62px]">
          <HelpPanel doc={doc} projectTitle={projectTitle} />
        </div>
      )}
    </div>
  );
}

/* ---------- Module header ---------- */

function ModuleHeaderInfo({
  module,
  state,
  doc,
  canEdit,
  onLoad,
}: {
  module: string;
  state?: ModuleState;
  doc?: CatalogEntry;
  canEdit: boolean;
  onLoad: () => void;
}) {
  return (
    <>
      {state?.loaded ? (
        <>
          <ConditionChips condition={state.condition} />
          {!state.here && state.file && (
            <span className="text-[11.5px] text-fg-subtle">loaded in {baseName(state.file)}</span>
          )}
        </>
      ) : (
        <Badge tone="neutral" className="px-1.5 py-0 text-[10.5px]">
          not loaded
        </Badge>
      )}
      {!state?.loaded && canEdit && doc && (
        <Button
          size="sm"
          variant="outline"
          className="h-6 px-2 text-[11.5px]"
          onClick={(e) => {
            e.stopPropagation();
            onLoad();
          }}
        >
          <Plus className="size-3" /> Load {module}
        </Button>
      )}
    </>
  );
}

/* ---------- View ---------- */

export function SettingsView({
  settings,
  catalog,
  docs,
  docsTitle,
  docsSources,
  docsLoading,
  allModules,
  onAllModulesChange,
  canEdit,
  onChange,
  onJumpToLine,
  onOpenFile,
  parseError,
}: {
  settings: Setting[];
  catalog?: FileCatalog;
  docs?: CatalogDocsMap;
  docsTitle?: string;
  docsSources?: string[];
  docsLoading?: boolean;
  allModules: boolean;
  onAllModulesChange: (v: boolean) => void;
  canEdit: boolean;
  onChange: (c: SettingChange) => void;
  onJumpToLine: (line: number) => void;
  onOpenFile?: (path: string) => void;
  parseError?: string;
}) {
  const [q, setQ] = useState("");
  const [filter, setFilter] = useState<Filter>("all");
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const [showUnset, setShowUnset] = useState<Record<string, boolean>>({});
  const [openHelp, setOpenHelp] = useState<Record<string, boolean>>({});
  const [aboutOpen, setAboutOpen] = useState<Record<string, boolean>>({});

  const docOf = (key?: string) => (key && docs ? docs.get(key) : undefined);
  const modules = useMemo(() => new Map((catalog?.modules ?? []).map((m) => [m.name, m])), [catalog]);
  const isKamailio = catalog?.project === "kamailio";
  const ql = q.trim().toLowerCase();

  const all = useMemo(() => {
    const groups = new Map<string, Group>();
    const put = (g: Omit<Group, "set" | "unset">, row: Row) => {
      let e = groups.get(g.id);
      if (!e) {
        e = { ...g, set: [], unset: [] };
        groups.set(g.id, e);
      }
      (row.type === "set" ? e.set : e.unset).push(row);
    };
    for (const s of settings) {
      const doc = docs?.get(s.doc ?? "");
      put(groupFor(s.kind, s.name, s.section, doc), { type: "set", id: s.key, s, doc });
    }
    for (const item of catalog?.unset ?? []) {
      const doc = docs?.get(item.key);
      const kind = doc?.kind ?? kindOf(item.key);
      put(groupFor(kind, doc?.name ?? nameOf(item.key), doc?.section, doc), {
        type: "unset",
        id: item.key,
        item,
        doc,
      });
    }
    // Loaded modules without any parameter rows here still get a header in
    // the file that loads them (via their loadmodule row), so nothing to add.
    for (const g of groups.values()) {
      g.set.sort((a, b) => {
        const sa = (a as Extract<Row, { type: "set" }>).s;
        const sb = (b as Extract<Row, { type: "set" }>).s;
        const la = sa.kind === "loadmodule" ? 0 : 1;
        const lb = sb.kind === "loadmodule" ? 0 : 1;
        return la - lb || sa.line - sb.line;
      });
      g.unset.sort((a, b) => a.id.localeCompare(b.id));
    }
    return [...groups.values()].sort((a, b) => a.rank - b.rank || a.title.localeCompare(b.title));
  }, [settings, catalog, docs]);

  const counts = useMemo(() => {
    let set = 0;
    let unset = 0;
    for (const g of all) {
      set += g.set.length;
      unset += g.unset.length;
    }
    return { set, unset, changed: settings.filter((s) => s.changed).length };
  }, [all, settings]);

  const groups = useMemo(() => {
    const keep = (r: Row) => {
      if (filter === "set" && r.type !== "set") return false;
      if (filter === "unset" && r.type !== "unset") return false;
      if (filter === "changed" && (r.type !== "set" || !r.s.changed)) return false;
      if (!ql) return true;
      if (r.type === "set") {
        return matches(ql, r.s.name, r.s.key, r.s.value, r.s.section, r.s.comment, r.doc?.description);
      }
      return matches(ql, r.doc?.name, r.item.key, r.doc?.description);
    };
    return all
      .map((g) => {
        const titleHit = !!ql && g.title.toLowerCase().includes(ql) && filter === "all";
        return {
          ...g,
          set: titleHit ? g.set : g.set.filter(keep),
          unset: titleHit ? g.unset : g.unset.filter(keep),
        };
      })
      .filter((g) => g.set.length + g.unset.length > 0);
  }, [all, filter, ql]);

  if (parseError) {
    return (
      <Empty icon={<Code2 className="size-6" />} title="This file can't be shown as settings right now">
        <p className="mono mt-1 text-err">{parseError}</p>
        <p className="mt-2">Fix it in Advanced mode.</p>
      </Empty>
    );
  }

  const toggle = (set: React.Dispatch<React.SetStateAction<Record<string, boolean>>>, id: string, def = false) =>
    set((c) => ({ ...c, [id]: !(c[id] ?? def) }));
  const total = counts.set + counts.unset;

  return (
    <div className="flex h-full flex-col">
      <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-2.5">
        <div className="relative">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-fg-subtle" />
          <Input
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder={`Search ${total} settings and their docs…`}
            className="h-7.5 w-80 pl-8"
          />
        </div>
        <Select value={filter} onChange={(e) => setFilter(e.target.value as Filter)} className="h-7.5">
          <option value="all">All settings</option>
          <option value="set">Set in this file ({counts.set})</option>
          {catalog && <option value="unset">Not set ({counts.unset})</option>}
          <option value="changed">Changed in draft ({counts.changed})</option>
        </Select>
        {isKamailio && (
          <Tip content="Also list the parameters of the Kamailio modules this instance doesn't load (in the main script).">
            <label className="flex cursor-pointer items-center gap-2 text-[12.5px] text-fg-muted">
              <Switch checked={allModules} onCheckedChange={onAllModulesChange} label="Show all modules" />
              All modules
            </label>
          </Tip>
        )}
        <div className="ml-auto flex items-center gap-3 text-[12px] text-fg-subtle">
          {docsTitle && (
            <Tip
              content={
                <div className="max-w-sm space-y-1">
                  <div>Settings catalog generated from the upstream sources:</div>
                  {docsSources?.map((s) => (
                    <div key={s} className="mono break-all text-[11px]">
                      {s}
                    </div>
                  ))}
                </div>
              }
            >
              <span className="inline-flex items-center gap-1">
                <BookOpen className="size-3.5" /> {docsTitle}
              </span>
            </Tip>
          )}
          {docsLoading && <span>Loading docs…</span>}
          <span>Changes go to the draft; nothing is live until you apply.</span>
        </div>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {groups.length === 0 ? (
          <Empty title={total ? "No settings match" : "No settings found in this file"}>
            {!total && "Edit it in Advanced mode."}
          </Empty>
        ) : (
          groups.map((g) => {
            const searching = !!ql || filter !== "all";
            // Groups with nothing set start collapsed, unless searching.
            const isCollapsed = searching ? !!collapsed[g.id] : (collapsed[g.id] ?? g.set.length === 0);
            const unsetOpen = searching || (showUnset[g.id] ?? false);
            const modDoc = g.module ? docOf(`loadmodule:${g.module}`) : undefined;
            const modState = g.module ? modules.get(g.module) : undefined;
            const changed = g.set.some((r) => r.type === "set" && r.s.changed);
            return (
              <section key={g.id} className="border-b border-line/70">
                <div className="sticky top-0 z-10 flex w-full items-center gap-2 bg-surface/95 px-4 py-2 backdrop-blur">
                  <button
                    onClick={() => toggle(setCollapsed, g.id, !searching && g.set.length === 0)}
                    className="flex min-w-0 items-center gap-2 text-left"
                    aria-expanded={!isCollapsed}
                  >
                    <ChevronRight
                      className={cn("size-3.5 text-fg-subtle transition-transform", !isCollapsed && "rotate-90")}
                    />
                    {g.module && <FileText className="size-3.5 text-fg-subtle" />}
                    <span className={cn("text-[12.5px] font-semibold text-fg", g.module && "mono")}>{g.title}</span>
                    <span className="text-[12px] text-fg-subtle">
                      {g.set.length}
                      {g.unset.length > 0 && ` · ${g.unset.length} not set`}
                    </span>
                  </button>
                  {changed && <Badge tone="warn">changed</Badge>}
                  {g.module && (
                    <ModuleHeaderInfo
                      module={g.module}
                      state={modState}
                      doc={modDoc}
                      canEdit={canEdit}
                      onLoad={() =>
                        onChange({ key: `loadmodule:${g.module}`, value: "", enabled: true, create: true })
                      }
                    />
                  )}
                  {modDoc && (
                    <div className="ml-auto flex items-center gap-0.5">
                      {modDoc.description && (
                        <button
                          onClick={() => toggle(setAboutOpen, g.id)}
                          className={cn(
                            "rounded px-1.5 py-0.5 text-[11.5px] text-fg-subtle hover:bg-surface-3 hover:text-fg",
                            aboutOpen[g.id] && "bg-surface-3 text-fg",
                          )}
                        >
                          About
                        </button>
                      )}
                      {modDoc.url && (
                        <a
                          href={modDoc.url}
                          target="_blank"
                          rel="noreferrer"
                          className="rounded p-1 text-fg-subtle hover:bg-surface-3 hover:text-accent"
                          title={`${g.module} module documentation`}
                        >
                          <ExternalLink className="size-3.5" />
                        </a>
                      )}
                    </div>
                  )}
                </div>
                {aboutOpen[g.id] && modDoc?.description && (
                  <div className="mx-4 mb-2 rounded-md border border-line bg-surface-2 px-3 py-2.5 text-[12.5px] leading-relaxed text-fg-muted">
                    <DocText text={modDoc.description} />
                  </div>
                )}
                {!isCollapsed && (
                  <div className="pb-1">
                    {g.set.map(
                      (r) =>
                        r.type === "set" && (
                          <SetRow
                            key={r.id}
                            row={r}
                            canEdit={canEdit}
                            open={!!openHelp[r.id]}
                            onToggle={() => toggle(setOpenHelp, r.id)}
                            onChange={onChange}
                            onJumpToLine={onJumpToLine}
                            projectTitle={docsTitle}
                            docsReady={!!docs}
                            moduleKnown={!!docs?.get(`loadmodule:${r.s.section}`)}
                          />
                        ),
                    )}
                    {g.unset.length > 0 &&
                      (unsetOpen ? (
                        <>
                          {!searching && (
                            <button
                              onClick={() => toggle(setShowUnset, g.id)}
                              className="ml-[62px] px-0 py-1 text-[11.5px] text-fg-subtle hover:text-accent"
                            >
                              Hide {g.unset.length} not set
                            </button>
                          )}
                          {g.unset.map(
                            (r) =>
                              r.type === "unset" && (
                                <UnsetRow
                                  key={r.id}
                                  row={r}
                                  canEdit={canEdit}
                                  open={!!openHelp[r.id]}
                                  onToggle={() => toggle(setOpenHelp, r.id)}
                                  onChange={onChange}
                                  onOpenFile={onOpenFile}
                                  projectTitle={docsTitle}
                                />
                              ),
                          )}
                        </>
                      ) : (
                        <button
                          onClick={() => toggle(setShowUnset, g.id)}
                          className="ml-[62px] flex items-center gap-1 py-1 text-[11.5px] text-fg-subtle hover:text-accent"
                        >
                          <Plus className="size-3" />
                          {g.unset.length} more {g.unset.length === 1 ? "setting" : "settings"} not set
                          {g.set.length === 0 ? "" : " (using defaults)"}
                        </button>
                      ))}
                  </div>
                )}
              </section>
            );
          })
        )}
      </div>
    </div>
  );
}
