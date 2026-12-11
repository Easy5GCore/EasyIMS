import { useEffect, useMemo, useRef, useState } from "react";
import {
  Link,
  useNavigate,
  useParams,
  useSearch,
} from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, Download, EyeOff, GitCommitVertical } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Empty,
  ErrorBox,
  PageHeader,
  Segmented,
  Spinner,
  Switch,
} from "@/components/ui";
import { fmtDuration, fmtTime, stateTone, useTraceLive } from "./trace";

type Flow = Schemas["TraceFlow"];
type FlowMessage = Schemas["TraceFlowMessage"];

// Lanes shrink from COL_W to MIN_COL_W to fit the card before it scrolls.
const COL_W = 150;
const MIN_COL_W = 100;
const ROW_H = 30;
const HEAD_H = 44;
const TIME_W = 92;

export function TraceDetailPage() {
  const { id } = useParams({ strict: false }) as { id: string };
  const search = useSearch({ strict: false }) as { view?: string };
  const navigate = useNavigate();
  const qc = useQueryClient();
  const view = search.view === "path" ? "path" : "ladder";
  const [selected, setSelected] = useState<number | null>(null);
  const did = Number(id);

  const flow = useQuery({
    queryKey: ["trace", "flow", did],
    queryFn: () =>
      unwrap(
        api.GET("/trace/dialogs/{id}/flow", { params: { path: { id: did } } }),
      ),
  });
  const analysis = useQuery({
    queryKey: ["trace", "analysis", did],
    queryFn: () =>
      unwrap(
        api.GET("/trace/dialogs/{id}/analysis", {
          params: { path: { id: did } },
        }),
      ),
  });
  const refresh = useMemo(
    () => () => {
      void qc.invalidateQueries({ queryKey: ["trace", "flow", did] });
    },
    [qc, did],
  );
  useTraceLive(refresh);

  const d = flow.data?.dialog;
  const a = analysis.data;
  const msgId = selected ?? null;

  return (
    <Page wide>
      <PageHeader
        icon={<GitCommitVertical className="size-4.5" />}
        title={d ? `${d.method} ${d.from ? "from " + d.from : ""}` : "Trace"}
        description={
          d && (
            <span className="mono text-[12px]">
              {d.kind === "diameter" ? "Session-Id " : "Call-ID "}
              {d.key}
            </span>
          )
        }
        actions={
          <>
            <Link to="/trace">
              <Button>
                <ArrowLeft className="size-3.5" /> All traces
              </Button>
            </Link>
            <a href={`/api/v1/trace/dialogs/${did}/pcap`}>
              <Button>
                <Download className="size-3.5" /> pcap
              </Button>
            </a>
          </>
        }
      />
      <ErrorBox error={flow.error} className="mb-3" />
      {d && (
        <div className="mb-3 flex flex-wrap items-center gap-3 text-[13px]">
          <Badge tone={stateTone(d.state, d.failed)}>{d.state || "—"}</Badge>
          {d.final_status > 0 && (
            <span>
              {d.final_status} {d.final_reason}
            </span>
          )}
          <span className="text-fg-muted">
            {new Date(d.first_ts).toLocaleString()} ·{" "}
            {fmtDuration(d.duration_ms)} · {d.messages} messages
          </span>
          {d.to && (
            <span className="mono text-[12px] text-fg-muted">to {d.to}</span>
          )}
        </div>
      )}
      {a && (
        <Callout
          className="mb-3"
          tone={
            a.verdict === "ok"
              ? "ok"
              : a.verdict === "failed"
                ? "err"
                : a.verdict === "in_progress"
                  ? "info"
                  : "warn"
          }
          title={a.headline}
        >
          {a.details.length > 0 && (
            <ul className="ml-4 list-disc">
              {a.details.map((t, i) => (
                <li key={i}>{t}</li>
              ))}
            </ul>
          )}
        </Callout>
      )}
      <div className="mb-3">
        <Segmented
          value={view}
          onChange={(v) =>
            navigate({
              to: "/trace/$id",
              params: { id },
              search: v === "path" ? { view: "path" } : {},
            })
          }
          options={[
            { value: "ladder", label: "Ladder" },
            { value: "path", label: "Path & logs" },
          ]}
        />
      </div>
      {flow.isLoading ? (
        <div className="grid place-items-center py-10">
          <Spinner />
        </div>
      ) : view === "ladder" ? (
        flow.data && (
          <div className="flex flex-col gap-3 xl:flex-row">
            <Card className="min-w-0 flex-1 overflow-auto">
              <Ladder
                flow={flow.data}
                selected={msgId}
                onSelect={setSelected}
              />
              {flow.data.truncated && (
                <p className="px-3 py-2 text-[12px] text-warn">
                  Only the first 2,000 messages are drawn.
                </p>
              )}
            </Card>
            <div className="xl:w-[520px] xl:shrink-0">
              {msgId ? (
                <MessagePanel id={msgId} />
              ) : (
                <Card>
                  <Empty title="Select a message">
                    Click an arrow to see the message with its decoded fields.
                    Diameter related by user, UE address and time is drawn
                    dashed.
                  </Empty>
                </Card>
              )}
            </div>
          </div>
        )
      ) : (
        <PathAndLogs
          analysis={a}
          loading={analysis.isLoading}
          error={analysis.error}
        />
      )}
    </Page>
  );
}

function arrowTone(m: FlowMessage) {
  if (m.error) return "text-err";
  if (m.proto === "diameter") return "text-info";
  if (!m.is_request && m.status >= 200 && m.status < 300) return "text-ok";
  if (!m.is_request && (m.status === 401 || m.status === 407))
    return "text-warn";
  return "text-fg";
}

function Ladder({
  flow,
  selected,
  onSelect,
}: {
  flow: Flow;
  selected: number | null;
  onSelect: (id: number) => void;
}) {
  const parts = flow.participants;
  const msgs = flow.messages;
  const box = useRef<HTMLDivElement>(null);
  const [avail, setAvail] = useState(0);
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setAvail(e.contentRect.width));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const colW = avail
    ? Math.max(
        MIN_COL_W,
        Math.min(COL_W, Math.floor((avail - TIME_W) / parts.length)),
      )
    : COL_W;
  const maxLabel = Math.floor((colW - 16) / 6.5);
  const width = TIME_W + parts.length * colW;
  const height = HEAD_H + msgs.length * ROW_H + 12;
  const x = (i: number) => TIME_W + i * colW + colW / 2;
  const t0 = msgs.length ? new Date(msgs[0].ts).getTime() : 0;
  return (
    <div ref={box}>
      {msgs.length === 0 ? (
        <Empty title="No messages" />
      ) : (
        <svg
          width={width}
          height={height}
          className="block text-[11px]"
          role="img"
        >
          <defs>
            <marker
              id="arrow"
              viewBox="0 0 10 10"
              refX="9"
              refY="5"
              markerWidth="7"
              markerHeight="7"
              orient="auto-start-reverse"
            >
              <path d="M0,0 L10,5 L0,10 z" fill="context-stroke" />
            </marker>
          </defs>
          {parts.map((p, i) => (
            <g key={p.key}>
              <title>{p.addrs.join("\n")}</title>
              <rect
                x={x(i) - colW / 2 + 8}
                y={6}
                width={colW - 16}
                height={26}
                rx={5}
                className="fill-surface-2 stroke-line"
              />
              <text
                x={x(i)}
                y={23}
                textAnchor="middle"
                className="fill-fg font-semibold"
              >
                {p.label.length > maxLabel
                  ? p.label.slice(0, maxLabel - 1) + "…"
                  : p.label}
              </text>
              <line
                x1={x(i)}
                x2={x(i)}
                y1={HEAD_H - 10}
                y2={height}
                className="stroke-line"
                strokeDasharray="3 3"
              />
            </g>
          ))}
          {msgs.map((m, r) => {
            const y = HEAD_H + r * ROW_H + ROW_H / 2 + 4;
            const x1 = x(m.from);
            const x2 = x(m.to);
            const self = m.from === m.to;
            const mid = self ? x1 + 34 : (x1 + x2) / 2;
            const sel = selected === m.id;
            const dt = (new Date(m.ts).getTime() - t0) / 1000;
            return (
              <g
                key={m.id + "-" + r}
                onClick={() => onSelect(m.id)}
                className={cn("cursor-pointer", arrowTone(m))}
              >
                <title>
                  {`${m.src} → ${m.dst} (${m.transport}, ${m.source}${m.node ? " " + m.node : ""})\n${fmtTime(m.ts)}`}
                </title>
                <rect
                  x={0}
                  y={y - ROW_H / 2 - 4}
                  width={width}
                  height={ROW_H}
                  className={
                    sel
                      ? "fill-accent-soft"
                      : "fill-transparent hover:fill-surface-2"
                  }
                />
                <text x={6} y={y + 3} className="mono fill-fg-subtle">
                  +{dt.toFixed(3)}s
                </text>
                {self ? (
                  <path
                    d={`M${x1},${y - 6} h28 v12 h-28`}
                    fill="none"
                    stroke="currentColor"
                    strokeWidth={1.4}
                    markerEnd="url(#arrow)"
                  />
                ) : (
                  <line
                    x1={x1}
                    x2={x2}
                    y1={y}
                    y2={y}
                    stroke="currentColor"
                    strokeWidth={sel ? 2.2 : 1.4}
                    strokeDasharray={m.related ? "5 3" : undefined}
                    markerEnd="url(#arrow)"
                  />
                )}
                <text
                  x={mid}
                  y={y - 5}
                  textAnchor="middle"
                  fill="currentColor"
                  className={cn(m.is_request && "font-semibold")}
                >
                  {m.label.length > 34 ? m.label.slice(0, 33) + "…" : m.label}
                </text>
              </g>
            );
          })}
        </svg>
      )}
    </div>
  );
}

function MessagePanel({ id }: { id: number }) {
  const msg = useQuery({
    queryKey: ["trace", "message", id],
    queryFn: () =>
      unwrap(api.GET("/trace/messages/{id}", { params: { path: { id } } })),
    staleTime: Infinity,
  });
  const m = msg.data;
  return (
    <Card className="overflow-hidden">
      <ErrorBox error={msg.error} />
      {!m ? (
        <div className="grid place-items-center py-10">
          <Spinner />
        </div>
      ) : (
        <>
          <CardHeader
            title={m.summary}
            description={
              <span className="mono text-[12px]">
                {m.src_role && <b>{m.src_role} </b>}
                {m.src} → {m.dst_role && <b>{m.dst_role} </b>}
                {m.dst} · {m.transport} · {fmtTime(m.ts)} · {m.source}
                {m.node && ` (${m.node})`}
              </span>
            }
            actions={
              m.masked && (
                <Badge
                  tone="accent"
                  title="Keys and authentication vectors are never stored"
                >
                  <EyeOff className="size-3" /> secrets masked
                </Badge>
              )
            }
          />
          <div className="max-h-[70vh] overflow-auto">
            <table className="w-full text-[12px]">
              <tbody>
                {m.fields.map((f, i) => (
                  <tr key={i} className="border-b border-line align-top">
                    <td className="px-3 py-1 whitespace-nowrap text-fg-subtle">
                      {f.name}
                    </td>
                    <td className="mono px-3 py-1 break-all">{f.value}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            {m.proto === "diameter" ? (
              <div className="mono px-3 py-2 text-[12px] leading-5">
                {m.avps.map((a, i) => (
                  <div
                    key={i}
                    style={{ paddingLeft: a.depth * 16 }}
                    className="break-all"
                  >
                    <span className="text-fg-muted">{a.name}</span>{" "}
                    {a.masked ? (
                      <Badge tone="accent">hidden</Badge>
                    ) : (
                      <span>{a.value}</span>
                    )}
                  </div>
                ))}
              </div>
            ) : (
              <pre className="mono border-t border-line bg-bg px-3 py-2 text-[12px] leading-5 whitespace-pre-wrap break-all">
                {m.raw}
              </pre>
            )}
          </div>
        </>
      )}
    </Card>
  );
}

function PathAndLogs({
  analysis,
  loading,
  error,
}: {
  analysis?: Schemas["TraceAnalysis"];
  loading: boolean;
  error: unknown;
}) {
  const [onlyMatching, setOnlyMatching] = useState(false);
  if (loading)
    return (
      <div className="grid place-items-center py-10">
        <Spinner />
      </div>
    );
  if (!analysis) return <ErrorBox error={error} />;
  const logs = onlyMatching
    ? analysis.logs.filter((l) => l.match)
    : analysis.logs;
  return (
    <div className="flex flex-col gap-3">
      <Card className="overflow-hidden">
        <CardHeader
          title="Path"
          description={
            analysis.failed_at
              ? `Stopped at ${analysis.failed_at}`
              : "The initial request, its final responses and the Diameter around it"
          }
        />
        <ol className="px-4 py-2 text-[13px]">
          {analysis.path.map((h, i) => (
            <li
              key={i}
              className={cn(
                "flex gap-3 py-0.5",
                h.error && "text-err",
                h.proto === "diameter" && !h.error && "text-info",
              )}
            >
              <span className="mono w-28 shrink-0 text-[12px] text-fg-subtle">
                {fmtTime(h.ts)}
              </span>
              <span className="w-64 shrink-0 truncate">
                {h.from} → {h.to}
              </span>
              <span className="font-medium">{h.label}</span>
            </li>
          ))}
        </ol>
      </Card>
      <Card className="overflow-hidden">
        <CardHeader
          title="Logs"
          description={`${analysis.units.join(", ") || "no units"} · ${fmtTime(analysis.from)} – ${fmtTime(analysis.until)}`}
          actions={
            <Switch
              checked={onlyMatching}
              onCheckedChange={setOnlyMatching}
              label="Only lines about this dialog"
            />
          }
        />
        {analysis.logs_error && (
          <Callout tone="warn" className="mx-3 my-2">
            {analysis.logs_error}
          </Callout>
        )}
        {logs.length === 0 ? (
          <Empty title="No log lines in this window" />
        ) : (
          <div className="mono max-h-[60vh] overflow-auto bg-bg px-3 py-2 text-[12px] leading-[19px]">
            {logs.map((l, i) => (
              <div
                key={i}
                className={cn(
                  "flex gap-3 whitespace-pre-wrap break-all",
                  l.match && "bg-accent-soft",
                  l.priority <= 3 && "text-err",
                  l.priority === 4 && "text-warn",
                )}
              >
                <span className="shrink-0 text-fg-subtle">{fmtTime(l.ts)}</span>
                <span className="w-40 shrink-0 truncate text-fg-muted">
                  {l.unit.replace(".service", "")}
                </span>
                <span className="min-w-0">{l.message}</span>
              </div>
            ))}
          </div>
        )}
      </Card>
    </div>
  );
}
