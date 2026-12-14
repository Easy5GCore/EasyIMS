import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Popover } from "radix-ui";
import {
  ArrowDownToLine,
  ChevronDown,
  Download,
  History,
  Pause,
  Play,
  Regex,
  ScrollText,
  Send,
  X,
} from "lucide-react";
import { api, errorMessage, unwrap, type Schemas } from "@/lib/api";
import { socket, type WsEvent } from "@/lib/ws";
import { cn } from "@/lib/utils";
import { useCan } from "@/lib/auth";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Card,
  Dot,
  Empty,
  ErrorBox,
  Input,
  Menu,
  MenuItem,
  PageHeader,
  Segmented,
  Select,
  Spinner,
  Tip,
} from "@/components/ui";
import { ShippingPanel } from "@/components/logs/Shipping";
import { PRIORITIES, useLogFunctions } from "@/components/logs/common";

type LogLine = Schemas["LogLine"];
type LogFunction = Schemas["LogFunction"];
type LogPage = Schemas["LogPage"];

/* ---------- URL state ---------- */

const SEARCH_KEYS = [
  "tab",
  "fn",
  "unit",
  "prio",
  "q",
  "re",
  "callid",
  "sub",
  "ip",
  "range",
  "since",
  "until",
] as const;
export type LogsSearch = Partial<Record<(typeof SEARCH_KEYS)[number], string>>;

/** validateLogsSearch keeps the log filter in the URL (shareable views). */
export function validateLogsSearch(s: Record<string, unknown>): LogsSearch {
  const out: LogsSearch = {};
  for (const k of SEARCH_KEYS) {
    const v = s[k];
    if ((typeof v === "string" && v !== "") || typeof v === "number") {
      out[k] = String(v);
    }
  }
  return out;
}

const RANGES: { value: string; label: string; ms?: number }[] = [
  { value: "", label: "Live" },
  { value: "15m", label: "Last 15 minutes", ms: 15 * 60_000 },
  { value: "1h", label: "Last hour", ms: 3_600_000 },
  { value: "6h", label: "Last 6 hours", ms: 6 * 3_600_000 },
  { value: "24h", label: "Last 24 hours", ms: 24 * 3_600_000 },
  { value: "7d", label: "Last 7 days", ms: 7 * 24 * 3_600_000 },
  { value: "custom", label: "Custom range…" },
];

const split = (s?: string) => (s ? s.split(",").filter(Boolean) : []);

type Params = {
  fn?: string;
  unit?: string;
  prio?: number;
  q?: string;
  re?: boolean;
  callid?: string;
  sub?: string;
  ip?: string;
  since?: string;
  until?: string;
};

/** params turns the URL state into API filter parameters. */
function toParams(s: LogsSearch): Params {
  const p: Params = {};
  if (s.fn) p.fn = s.fn;
  if (s.unit) p.unit = s.unit;
  const prio = Number(s.prio ?? 7);
  if (prio >= 0 && prio < 7) p.prio = prio;
  if (s.q) {
    p.q = s.q;
    if (s.re === "1") p.re = true;
  }
  if (s.callid) p.callid = s.callid;
  if (s.sub) p.sub = s.sub;
  if (s.ip) p.ip = s.ip;
  const r = RANGES.find((x) => x.value === (s.range ?? ""));
  if (r?.ms) p.since = new Date(Date.now() - r.ms).toISOString();
  if (s.range === "custom") {
    const iso = (v?: string) => {
      const d = v ? new Date(v) : undefined;
      return d && !isNaN(d.getTime()) ? d.toISOString() : undefined;
    };
    p.since = iso(s.since);
    p.until = iso(s.until);
  }
  return p;
}

/** queryString encodes params like the server's filter (sorted keys). */
function queryString(p: Params, withTime: boolean) {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(p).sort(([a], [b]) =>
    a.localeCompare(b),
  )) {
    if (v === undefined || v === "" || v === false) continue;
    if (!withTime && (k === "since" || k === "until")) continue;
    q.set(k, v === true ? "1" : String(v));
  }
  return q.toString();
}

/* ---------- data ---------- */

const PAGE = 500;
const MAX_LIVE = 10_000; // lines kept while following
const MAX_TOTAL = 30_000; // hard cap, also when scrolling back

function fetchPage(
  p: Params,
  extra: { before?: string; after?: string; limit?: number },
): Promise<LogPage> {
  return unwrap(
    api.GET("/logs", {
      params: { query: { ...p, limit: extra.limit ?? PAGE, ...extra } },
    }),
  );
}

const tsKey = (l: LogLine) => Date.parse(l.ts);

/** merge combines line lists by journal cursor, oldest first. */
function merge(a: LogLine[], b: LogLine[]): LogLine[] {
  if (a.length === 0) return b;
  if (b.length === 0) return a;
  const seen = new Set(a.map((l) => l.cursor));
  const add = b.filter((l) => !seen.has(l.cursor));
  if (add.length === 0) return a;
  const last = tsKey(a[a.length - 1]);
  if (add.every((l) => tsKey(l) >= last)) return [...a, ...add];
  return [...a, ...add]
    .map((l, i) => ({ l, i, t: tsKey(l) }))
    .sort((x, y) => x.t - y.t || x.i - y.i)
    .map((x) => x.l);
}

/* ---------- presentation ---------- */

function prioClass(p: number) {
  if (p <= 3) return "text-err";
  if (p === 4) return "text-warn";
  if (p === 5) return "text-info";
  if (p >= 7) return "text-fg-subtle";
  return "text-fg";
}

function fmtTs(ts: string) {
  const d = new Date(ts);
  const t = d.toLocaleTimeString(undefined, { hour12: false });
  const ms = String(d.getMilliseconds()).padStart(3, "0");
  const today = new Date().toDateString() === d.toDateString();
  const day = today
    ? ""
    : d.toLocaleDateString(undefined, { month: "short", day: "2-digit" }) + " ";
  return `${day}${t}.${ms}`;
}

const Row = memo(function Row({ l, fn }: { l: LogLine; fn: string }) {
  const p = PRIORITIES[l.priority] ?? PRIORITIES[6];
  return (
    <div
      className={cn(
        "flex gap-3 border-l-2 border-transparent px-3 hover:bg-surface-2/70",
        l.priority <= 3 && "border-err bg-err-soft/30",
        l.priority === 4 && "border-warn",
      )}
      style={{ contentVisibility: "auto", containIntrinsicSize: "auto 19px" }}
      title={`${l.unit || "kernel"} · ${p.label.toLowerCase()} · ${l.ident ?? ""}${l.pid ? `[${l.pid}]` : ""}`}
    >
      <span className="shrink-0 text-fg-subtle tabular-nums">
        {fmtTs(l.ts)}
      </span>
      <span className="w-[76px] shrink-0 truncate text-fg-muted">{fn}</span>
      <span className={cn("w-[50px] shrink-0", prioClass(l.priority))}>
        {p.short}
      </span>
      <span
        className={cn(
          "min-w-0 flex-1 break-all whitespace-pre-wrap",
          prioClass(l.priority),
        )}
      >
        {l.message}
      </span>
    </div>
  );
});

const GROUP_LABELS: Record<string, string> = {
  ims: "IMS",
  hss: "Subscriber data",
  media: "Media",
  pstn: "PSTN Breakout",
  sms: "SMS",
  mmtel: "MMTel services",
  data: "Data stores",
  host: "Host",
  management: "Management",
  monitoring: "Monitoring",
  charging: "Charging",
};

function FunctionPicker({
  functions,
  fn,
  unit,
  onChange,
}: {
  functions: LogFunction[];
  fn: string[];
  unit: string[];
  onChange: (fn: string[], unit: string[]) => void;
}) {
  const groups = useMemo(() => {
    const m = new Map<string, LogFunction[]>();
    for (const f of functions) m.set(f.group, [...(m.get(f.group) ?? []), f]);
    return [...m.entries()];
  }, [functions]);
  const n = fn.length + unit.length;
  const label =
    n === 0
      ? "All functions except firewall"
      : n === 1 && fn.length === 1
        ? (functions.find((f) => f.id === fn[0])?.title ?? fn[0])
        : n === 1
          ? unit[0].replace(/\.service$/, "")
          : `${n} selected`;
  const toggleFn = (f: LogFunction) => {
    if (fn.includes(f.id))
      onChange(
        fn.filter((x) => x !== f.id),
        unit,
      );
    else
      onChange(
        [...fn, f.id],
        unit.filter((u) => !f.units.includes(u)),
      );
  };
  const toggleUnit = (u: string) =>
    onChange(fn, unit.includes(u) ? unit.filter((x) => x !== u) : [...unit, u]);
  return (
    <Popover.Root>
      <Popover.Trigger asChild>
        <Button className="w-52 justify-between" aria-label="Functions">
          <span className="truncate">{label}</span>
          <ChevronDown className="size-3.5 shrink-0 text-fg-muted" />
        </Button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          align="start"
          sideOffset={4}
          className="z-50 max-h-[70vh] w-80 overflow-auto rounded-lg border border-line bg-surface p-2 text-sm shadow-lg"
        >
          <div className="mb-1 flex items-center justify-between px-1">
            <span className="label-caps">Functions</span>
            <button
              className="text-xs text-accent hover:underline disabled:text-fg-subtle disabled:no-underline"
              disabled={n === 0}
              onClick={() => onChange([], [])}
            >
              Show all
            </button>
          </div>
          {groups.map(([g, fs]) => (
            <div key={g} className="mt-1.5">
              <div className="px-1 pb-0.5 text-[11px] font-medium text-fg-subtle">
                {GROUP_LABELS[g] ?? g}
              </div>
              {fs.map((f) => {
                const on = fn.includes(f.id);
                return (
                  <div key={f.id}>
                    <label className="flex cursor-pointer items-center gap-2 rounded px-1.5 py-1 hover:bg-surface-2">
                      <input
                        type="checkbox"
                        checked={on}
                        onChange={() => toggleFn(f)}
                      />
                      <span className="flex-1">{f.title}</span>
                      <span className="mono text-[11px] text-fg-subtle">
                        {f.kernel
                          ? "kernel"
                          : f.units.length === 1
                            ? f.units[0].replace(/\.service$/, "")
                            : `${f.units.length} units`}
                      </span>
                    </label>
                    {f.units.length > 1 &&
                      f.units.map((u) => (
                        <label
                          key={u}
                          className="ml-6 flex cursor-pointer items-center gap-2 rounded px-1.5 py-0.5 hover:bg-surface-2"
                        >
                          <input
                            type="checkbox"
                            checked={on || unit.includes(u)}
                            disabled={on}
                            onChange={() => toggleUnit(u)}
                          />
                          <span className="mono text-[12px] text-fg-muted">
                            {u.replace(/\.service$/, "")}
                          </span>
                        </label>
                      ))}
                  </div>
                );
              })}
            </div>
          ))}
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}

/** A text input that commits after a pause in typing, or on Enter. */
function DebouncedInput({
  value,
  onCommit,
  className,
  ...rest
}: {
  value: string;
  onCommit: (v: string) => void;
  className?: string;
  placeholder?: string;
  "aria-label"?: string;
}) {
  const [v, setV] = useState(value);
  useEffect(() => setV(value), [value]);
  useEffect(() => {
    if (v === value) return;
    const t = window.setTimeout(() => onCommit(v.trim()), 500);
    return () => window.clearTimeout(t);
  }, [v, value, onCommit]);
  return (
    <div className={cn("relative", className)}>
      <Input
        value={v}
        onChange={(e) => setV(e.target.value)}
        onKeyDown={(e) => e.key === "Enter" && onCommit(v.trim())}
        className="pr-7"
        {...rest}
      />
      {v && (
        <button
          className="absolute top-1/2 right-2 -translate-y-1/2 text-fg-subtle hover:text-fg"
          aria-label="Clear"
          onClick={() => {
            setV("");
            onCommit("");
          }}
        >
          <X className="size-3.5" />
        </button>
      )}
    </div>
  );
}

/* ---------- the live log ---------- */

function LiveLog({
  search,
  set,
}: {
  search: LogsSearch;
  set: (patch: LogsSearch) => void;
}) {
  const functions = useLogFunctions();
  const fnTitle = useMemo(() => {
    const m = new Map<string, string>();
    for (const f of functions.data ?? []) m.set(f.id, f.title);
    return m;
  }, [functions.data]);

  // Relative ranges are resolved when the filter changes (or on reload).
  const [reload, setReload] = useState(0);
  const params = useMemo(
    () => toParams(search),
    [JSON.stringify(search), reload],
  );
  const live = !params.until;
  const topic = "logs:?" + queryString(params, false);
  const paramsKey = JSON.stringify(params);

  const [lines, setLines] = useState<LogLine[]>([]);
  const linesRef = useRef<LogLine[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string>();
  const [older, setOlder] = useState<{ cursor?: string; more: boolean }>({
    more: false,
  });
  const [truncated, setTruncated] = useState(false);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [paused, setPaused] = useState(false);
  const pausedRef = useRef(false);
  const pending = useRef<LogLine[]>([]);
  const overflow = useRef(false);
  const [pendingCount, setPendingCount] = useState(0);
  const [dropped, setDropped] = useState(0);
  const [streamErr, setStreamErr] = useState<string>();
  const trimmed = useRef(false);
  const gen = useRef(0);

  const scroller = useRef<HTMLDivElement>(null);
  const atBottom = useRef(true);
  const prependAnchor = useRef<number | null>(null);

  const apply = useCallback((fn: (prev: LogLine[]) => LogLine[]) => {
    setLines((prev) => {
      let next = fn(prev);
      const cap = atBottom.current ? MAX_LIVE : MAX_TOTAL;
      if (next.length > cap) {
        next = next.slice(next.length - cap);
        trimmed.current = true;
      }
      linesRef.current = next;
      return next;
    });
  }, []);

  const loadTail = useCallback(
    async (g: number, p: Params) => {
      try {
        const r = await fetchPage(p, {});
        if (g !== gen.current) return;
        apply((prev) => merge(r.entries, prev));
        setOlder({ cursor: r.older_cursor, more: r.more });
        setTruncated(!!r.truncated);
        setError(undefined);
      } catch (e) {
        if (g === gen.current) setError(errorMessage(e));
      } finally {
        if (g === gen.current) setLoading(false);
      }
    },
    [apply],
  );

  // (Re)start whenever the filter changes.
  useEffect(() => {
    const g = ++gen.current;
    const p: Params = JSON.parse(paramsKey);
    linesRef.current = [];
    setLines([]);
    setLoading(true);
    setError(undefined);
    setOlder({ more: false });
    setTruncated(false);
    setDropped(0);
    setStreamErr(undefined);
    pending.current = [];
    overflow.current = false;
    setPendingCount(0);
    trimmed.current = false;
    atBottom.current = true;
    if (!live) {
      void loadTail(g, p);
      return;
    }
    let first = true;
    const onEvent = (e: WsEvent) => {
      if (g !== gen.current) return;
      switch (e.type) {
        case "subscribed": {
          if (first) {
            first = false;
            void loadTail(g, p);
            break;
          }
          // Reconnected: catch up after the newest line we have.
          const newest = linesRef.current.at(-1)?.cursor;
          if (!newest) {
            void loadTail(g, p);
            break;
          }
          fetchPage(p, { after: newest, limit: 5000 })
            .then((r) => {
              if (g !== gen.current) return;
              if (r.more) {
                linesRef.current = [];
                setLines([]);
                void loadTail(g, p);
              } else apply((prev) => merge(prev, r.entries));
            })
            .catch(() => {});
          break;
        }
        case "log_batch": {
          const b = e.data as { entries: LogLine[]; dropped?: number };
          setStreamErr(undefined);
          if (b.dropped) setDropped((d) => d + (b.dropped ?? 0));
          if (pausedRef.current) {
            pending.current.push(...b.entries);
            if (pending.current.length > MAX_LIVE) {
              pending.current = pending.current.slice(-MAX_LIVE);
              overflow.current = true;
            }
            setPendingCount(pending.current.length);
          } else {
            apply((prev) => merge(prev, b.entries));
          }
          break;
        }
        case "log_error":
          setStreamErr(String(e.data ?? "stream interrupted"));
          break;
        case "error":
          // The hub refused the topic or the stream didn't start.
          setStreamErr(String(e.data ?? "live stream refused"));
          if (e.data === "forbidden") {
            setError("You may not follow the log.");
            setLoading(false);
          }
          break;
      }
    };
    return socket.subscribe(topic, onEvent);
  }, [topic, paramsKey, live, loadTail, apply, reload]);

  const loadOlder = async () => {
    const before = linesRef.current[0]?.cursor ?? older.cursor;
    if (!before) return;
    const g = gen.current;
    setLoadingOlder(true);
    try {
      const r = await fetchPage(params, { before });
      if (g !== gen.current) return;
      const el = scroller.current;
      if (el) prependAnchor.current = el.scrollHeight - el.scrollTop;
      trimmed.current = false;
      apply((prev) => merge(r.entries, prev));
      setOlder({ cursor: r.older_cursor, more: r.more });
      setTruncated(!!r.truncated);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoadingOlder(false);
    }
  };

  const pause = () => {
    pausedRef.current = true;
    setPaused(true);
  };
  const resume = () => {
    pausedRef.current = false;
    setPaused(false);
    const batch = pending.current;
    pending.current = [];
    setPendingCount(0);
    atBottom.current = true;
    if (overflow.current) {
      overflow.current = false;
      setReload((n) => n + 1);
      return;
    }
    apply((prev) => merge(prev, batch));
  };

  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    if (prependAnchor.current !== null) {
      el.scrollTop = el.scrollHeight - prependAnchor.current;
      prependAnchor.current = null;
    } else if (atBottom.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [lines]);

  const fn = split(search.fn);
  const unit = split(search.unit);
  const range = search.range ?? "";
  const filtersActive = !!(
    search.fn ||
    search.unit ||
    (search.prio && search.prio !== "7") ||
    search.q ||
    search.callid ||
    search.sub ||
    search.ip ||
    search.range
  );
  const canOlder = older.more || trimmed.current;
  const exportHref = (format: "jsonl" | "syslog") =>
    `/api/v1/logs/export?${queryString(params, true)}${queryString(params, true) ? "&" : ""}format=${format}`;

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <FunctionPicker
          functions={functions.data ?? []}
          fn={fn}
          unit={unit}
          onChange={(f, u) =>
            set({
              fn: f.join(",") || undefined,
              unit: u.join(",") || undefined,
            })
          }
        />
        <Select
          aria-label="Priority"
          value={search.prio ?? "7"}
          onChange={(e) =>
            set({ prio: e.target.value === "7" ? undefined : e.target.value })
          }
          className="w-44"
        >
          {PRIORITIES.map((p) => (
            <option key={p.value} value={p.value}>
              {p.value === 7
                ? "All priorities"
                : p.value === 0
                  ? "Emergency only"
                  : `${p.label} and worse`}
            </option>
          ))}
        </Select>
        <div className="flex items-center">
          <DebouncedInput
            value={search.q ?? ""}
            onCommit={(q) => set({ q: q || undefined })}
            placeholder={
              search.re === "1" ? "Regular expression…" : "Search messages…"
            }
            aria-label="Search"
            className="w-64"
          />
          <Tip content="Regular expression (RE2)">
            <Button
              size="icon"
              variant={search.re === "1" ? "primary" : "ghost"}
              className="ml-1"
              aria-pressed={search.re === "1"}
              aria-label="Regular expression"
              onClick={() => set({ re: search.re === "1" ? undefined : "1" })}
            >
              <Regex className="size-4" />
            </Button>
          </Tip>
        </div>
        <Select
          aria-label="Time range"
          value={range}
          onChange={(e) =>
            set({
              range: e.target.value || undefined,
              ...(e.target.value !== "custom" && {
                since: undefined,
                until: undefined,
              }),
            })
          }
          className="w-44"
        >
          {RANGES.map((r) => (
            <option key={r.value} value={r.value}>
              {r.label}
            </option>
          ))}
        </Select>
        {range === "custom" && (
          <>
            <Input
              type="datetime-local"
              aria-label="From"
              className="w-52"
              value={search.since ?? ""}
              onChange={(e) => set({ since: e.target.value || undefined })}
            />
            <span className="text-fg-subtle">–</span>
            <Input
              type="datetime-local"
              aria-label="Until"
              className="w-52"
              value={search.until ?? ""}
              onChange={(e) => set({ until: e.target.value || undefined })}
            />
          </>
        )}
        <div className="ml-auto flex items-center gap-2">
          {live &&
            (paused ? (
              <Button variant="primary" onClick={resume}>
                <Play className="size-3.5" /> Resume
                {pendingCount > 0 && (
                  <Badge
                    tone="accent"
                    className="ml-0.5 bg-white/20 text-current"
                  >
                    {pendingCount > 9999 ? "9999+" : pendingCount}
                  </Badge>
                )}
              </Button>
            ) : (
              <Button onClick={pause}>
                <Pause className="size-3.5" /> Pause
              </Button>
            ))}
          <Menu
            trigger={
              <Button>
                <Download className="size-3.5" /> Download
              </Button>
            }
          >
            <MenuItem onSelect={() => download(exportHref("jsonl"))}>
              JSON lines (.jsonl)
            </MenuItem>
            <MenuItem onSelect={() => download(exportHref("syslog"))}>
              Syslog-style text (.log)
            </MenuItem>
          </Menu>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <span className="label-caps mr-1">Quick filters</span>
        <DebouncedInput
          value={search.callid ?? ""}
          onCommit={(v) => set({ callid: v || undefined })}
          placeholder="Call-ID"
          aria-label="Call-ID"
          className="w-56"
        />
        <DebouncedInput
          value={search.sub ?? ""}
          onCommit={(v) => set({ sub: v || undefined })}
          placeholder="IMSI, MSISDN or IMPU"
          aria-label="Subscriber"
          className="w-56"
        />
        <DebouncedInput
          value={search.ip ?? ""}
          onCommit={(v) => set({ ip: v || undefined })}
          placeholder="IP address"
          aria-label="IP address"
          className="w-44"
        />
        {filtersActive && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() =>
              set(
                Object.fromEntries(
                  SEARCH_KEYS.filter((k) => k !== "tab").map((k) => [
                    k,
                    undefined,
                  ]),
                ),
              )
            }
          >
            <X className="size-3.5" /> Clear filters
          </Button>
        )}
      </div>

      <ErrorBox error={error} />

      <Card className="flex min-h-0 flex-1 flex-col overflow-hidden">
        <div
          ref={scroller}
          onScroll={(e) => {
            const el = e.currentTarget;
            atBottom.current =
              el.scrollHeight - el.scrollTop - el.clientHeight < 40;
          }}
          className="mono min-h-0 flex-1 overflow-auto bg-bg py-1 text-[12px] leading-[19px]"
        >
          {loading ? (
            <div className="grid h-full place-items-center">
              <Spinner />
            </div>
          ) : lines.length === 0 ? (
            <Empty
              icon={<ScrollText className="size-6" />}
              title="No log lines"
            >
              {filtersActive
                ? "Nothing matches the filter yet."
                : live
                  ? "New lines appear here as they are written."
                  : "Nothing was logged in this time range."}
            </Empty>
          ) : (
            <>
              <div className="flex items-center justify-center gap-3 px-3 py-1.5 font-sans">
                {canOlder ? (
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={loadOlder}
                    loading={loadingOlder}
                  >
                    <History className="size-3.5" /> Load older lines
                  </Button>
                ) : (
                  <span className="text-xs text-fg-subtle">
                    Start of the matching log
                  </span>
                )}
                {truncated && (
                  <span className="text-xs text-warn">
                    The search stopped early; narrow the time range or filter.
                  </span>
                )}
              </div>
              {lines.map((l) => (
                <Row
                  key={l.cursor}
                  l={l}
                  fn={fnTitle.get(l.function) ?? l.function}
                />
              ))}
            </>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line px-3 py-1.5 text-xs text-fg-muted">
          {live ? (
            paused ? (
              <span className="flex items-center gap-1.5">
                <Dot tone="warn" /> Paused
                {pendingCount > 0 &&
                  ` · ${pendingCount} new line${pendingCount === 1 ? "" : "s"} waiting`}
              </span>
            ) : streamErr ? (
              <span className="flex items-center gap-1.5 text-warn">
                <Dot tone="warn" pulse /> Live updates interrupted: {streamErr}
              </span>
            ) : (
              <span className="flex items-center gap-1.5">
                <Dot tone="ok" pulse /> Following
              </span>
            )
          ) : (
            <span className="flex items-center gap-1.5">
              <Dot tone="neutral" /> Time range
            </span>
          )}
          <span>{lines.length.toLocaleString()} lines</span>
          {dropped > 0 && (
            <span className="text-warn">
              {dropped.toLocaleString()} lines skipped to keep up; narrow the
              filter
            </span>
          )}
          <span className="ml-auto">
            Secrets are masked before logs leave the host agent.
          </span>
          {live && !paused && (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                atBottom.current = true;
                const el = scroller.current;
                if (el) el.scrollTop = el.scrollHeight;
              }}
            >
              <ArrowDownToLine className="size-3.5" /> Latest
            </Button>
          )}
        </div>
      </Card>
    </div>
  );
}

function download(href: string) {
  const a = document.createElement("a");
  a.href = href;
  a.rel = "noopener";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

/* ---------- page ---------- */

export function LogsPage() {
  const search = useSearch({ strict: false }) as LogsSearch;
  const navigate = useNavigate();
  const can = useCan();
  const tab = search.tab === "shipping" ? "shipping" : "live";
  const set = useCallback(
    (patch: LogsSearch) =>
      navigate({
        to: "/logs",
        search: (prev: LogsSearch) => {
          const next: LogsSearch = { ...prev, ...patch };
          for (const k of Object.keys(next) as (keyof LogsSearch)[]) {
            if (next[k] === undefined || next[k] === "") delete next[k];
          }
          return next;
        },
        replace: true,
      }),
    [navigate],
  );
  return (
    <Page wide className="flex h-full flex-col">
      <PageHeader
        icon={<ScrollText className="size-4.5" />}
        title="Logs"
        description="Every IMS and host function in one place, live. Keys, vectors and passwords are masked before logs leave the host agent."
        actions={
          <Segmented
            value={tab}
            onChange={(v) => set({ tab: v === "live" ? undefined : v })}
            options={[
              {
                value: "live",
                label: (
                  <>
                    <ScrollText className="size-3.5" /> Live log
                  </>
                ),
              },
              {
                value: "shipping",
                label: (
                  <>
                    <Send className="size-3.5" /> Shipping
                  </>
                ),
                disabled: !can("logs.read"),
              },
            ]}
          />
        }
      />
      {tab === "live" ? (
        <LiveLog search={search} set={set} />
      ) : (
        <ShippingPanel />
      )}
    </Page>
  );
}
