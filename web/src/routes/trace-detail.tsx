import { useMemo, useState } from "react";
import {
  Link,
  useNavigate,
  useParams,
  useSearch,
} from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, Download, GitCommitVertical } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  Empty,
  ErrorBox,
  PageHeader,
  Segmented,
  Spinner,
} from "@/components/ui";
import { diagnose, whyTone } from "@/lib/explain/diagnose";
import { ExplainProvider } from "@/components/trace/Explain";
import { Ladder } from "@/components/trace/Ladder";
import { MessagePanel } from "@/components/trace/MessagePanel";
import { PathAndLogs } from "@/components/trace/PathAndLogs";
import { SplitPane } from "@/components/trace/SplitPane";
import { DiagnosisView } from "@/components/trace/Diagnosis";
import { useRoles } from "@/components/trace/hooks";
import { AccessSummary } from "@/components/trace/Access";
import { fmtDuration, fmtTime, stateTone, useTraceLive } from "./trace";
import { withBase } from "@/lib/env";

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
  const roles = useRoles(flow.data?.participants);
  const callids = useMemo(
    () => (d && d.kind !== "diameter" ? [d.key] : []),
    [d],
  );
  const tone = d ? whyTone(d) : undefined;
  const dg = useMemo(
    () => (d && tone ? diagnose(d, a, fmtTime) : undefined),
    [d, a, tone],
  );
  const msgId = selected ?? null;
  const flowMsg = flow.data?.messages.find((m) => m.id === msgId);

  return (
    <Page wide>
      <ExplainProvider>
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
              <a href={withBase(`/api/v1/trace/dialogs/${did}/pcap`)}>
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
            {d.kind !== "diameter" && (
              <AccessSummary mo={d.access_mo} mt={d.access_mt} kind={d.kind} />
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
        {dg && (
          <details
            className="panel group mb-3 px-4 py-2.5"
            open={tone === "err"}
          >
            <summary className="cursor-pointer text-sm font-semibold text-fg select-none">
              Why? Root cause and what to check
            </summary>
            <div className="mt-2">
              <DiagnosisView dg={dg} />
            </div>
          </details>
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
            <SplitPane
              storageKey="easyims.trace.split"
              left={
                <Card className="min-w-0 overflow-hidden">
                  <Ladder
                    flow={flow.data}
                    roles={roles}
                    selected={msgId}
                    onSelect={setSelected}
                  />
                  {flow.data.truncated && (
                    <p className="px-3 py-2 text-[12px] text-warn">
                      Only the first 2,000 messages are drawn.
                    </p>
                  )}
                </Card>
              }
              right={
                msgId ? (
                  <MessagePanel id={msgId} flowMsg={flowMsg} roles={roles} />
                ) : (
                  <Card>
                    <Empty title="Select a message">
                      Click an arrow (or focus the ladder and use the arrow
                      keys) to see the message, what it means and who sends it
                      to whom. Requests are colored by family, responses by
                      outcome; Diameter is dashed.
                    </Empty>
                  </Card>
                )
              }
            />
          )
        ) : (
          <PathAndLogs
            analysis={a}
            loading={analysis.isLoading}
            error={analysis.error}
            roles={roles}
            callids={callids}
          />
        )}
      </ExplainProvider>
    </Page>
  );
}
