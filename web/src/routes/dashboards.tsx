import { SectionLayout } from "@/components/layout/SectionLayout";
import type { SectionItem } from "@/lib/sectionnav";
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { ExternalLink, LineChart, RefreshCw } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { withBase } from "@/lib/env";
import { useTheme } from "@/lib/theme";
import { cn, fmtRelative } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Dot,
  ErrorBox,
  PageHeader,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { useLiveQuery } from "@/lib/live";

type Target = Schemas["ScrapeTarget"];

const jobLabel: Record<string, string> = {
  kamailio: "CSCF",
  rtpengine: "Media (rtpengine)",
  pyhss: "HSS (pyHSS)",
  node: "Host",
  mariadb: "MariaDB",
  redis: "Redis",
  prometheus: "Prometheus",
};

function targetName(t: Target) {
  const base = jobLabel[t.job] ?? t.job;
  return t.role
    ? `${base} ${t.role.toUpperCase().replace("CSCF", "-CSCF")}`
    : base;
}

function StatusItem({
  label,
  tone,
  value,
  detail,
  className,
}: {
  label: string;
  tone: "ok" | "warn" | "err" | "neutral";
  value: string;
  detail?: string;
  className?: string;
}) {
  return (
    <div className={cn("min-w-0 border-line px-4 py-3", className)}>
      <div className="text-[11.5px] text-fg-muted">{label}</div>
      <div className="mt-0.5 flex items-center gap-2">
        <Dot tone={tone} />
        <span className="truncate text-[15px] font-semibold">{value}</span>
      </div>
      {detail && (
        <div className="mt-0.5 truncate text-[11.5px] text-fg-muted">
          {detail}
        </div>
      )}
    </div>
  );
}

export function DashboardsPage() {
  const [theme] = useTheme();
  const q = useLiveQuery({
    topic: "status:observability",
    queryKey: ["observability"],
    queryFn: () => unwrap(api.GET("/observability")),
    refetchInterval: 5000,
  });
  const d = q.data;
  const [chosen, setChosen] = useState<string>();
  const uid = chosen ?? d?.dashboards[0]?.uid;
  const board = d?.dashboards.find((b) => b.uid === uid);
  const st = d?.status;
  const targets = st?.prometheus.targets ?? [];
  const up = targets.filter((t) => t.health === "up").length;
  const grafanaUp = !!st?.grafana.up;

  const boards: SectionItem<string>[] = (d?.dashboards ?? []).map((b) => ({ id: b.uid, label: b.title.replace(/^IMS: /, "") }));
  const body = (
    <Page wide>
      <PageHeader
        title="Dashboards"
        icon={<LineChart className="size-4.5" />}
        description="Metrics from every IMS function and the host, collected by Prometheus on this server and shown with Grafana."
        actions={
          <>
            <Button onClick={() => q.refetch()} loading={q.isFetching}>
              <RefreshCw className="size-3.5" /> Refresh
            </Button>
            {board && grafanaUp && (
              <a
                href={withBase(board.url)}
                target="_blank"
                rel="noopener"
                className="inline-flex h-8.5 items-center justify-center gap-1.5 rounded-md border border-line bg-surface px-3.5 text-sm font-medium whitespace-nowrap text-fg shadow-xs transition-colors hover:bg-surface-3"
              >
                <ExternalLink className="size-3.5" /> Open in Grafana
              </a>
            )}
          </>
        }
      />
      <ErrorBox error={q.error} />
      {q.isPending && (
        <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
          <Spinner /> Asking Prometheus and Grafana…
        </Card>
      )}
      {d && !d.enabled && (
        <Callout tone="info" title="Monitoring is off">
          Turn it on in{" "}
          <Link to="/ims" className="text-accent hover:underline">
            IMS setup
          </Link>{" "}
          (Services → Monitoring) and deploy.
        </Callout>
      )}
      {d && st && (
        <div className="space-y-4">
          {/* Borders per cell: divide-x leaves a stray edge and no row line in two columns. */}
          <Card className="grid grid-cols-2 lg:grid-cols-4">
            <StatusItem
              className="border-r"
              label="Prometheus"
              tone={st.prometheus.up ? "ok" : "err"}
              value={st.prometheus.up ? "Running" : "Not answering"}
              detail={
                st.prometheus.up
                  ? `version ${st.prometheus.version}`
                  : st.prometheus.error
              }
            />
            <StatusItem
              className="lg:border-r"
              label="Scrape targets"
              tone={
                targets.length === 0
                  ? "neutral"
                  : up === targets.length
                    ? "ok"
                    : "warn"
              }
              value={`${up} of ${targets.length} up`}
              detail={`kept ${d.retention}`}
            />
            <StatusItem
              className="border-t border-r lg:border-t-0"
              label="Grafana"
              tone={grafanaUp ? "ok" : "err"}
              value={grafanaUp ? "Running" : "Not answering"}
              detail={
                grafanaUp ? `version ${st.grafana.version}` : st.grafana.error
              }
            />
            <StatusItem
              className="border-t lg:border-t-0"
              label="Your Grafana role"
              tone="neutral"
              value={d.grafana_role}
              detail={
                d.grafana_role === "Viewer"
                  ? "view only"
                  : "may save copies of dashboards"
              }
            />
          </Card>

          {grafanaUp && board && (
            <Card className="overflow-hidden">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-3 py-2">
                <span className="min-w-0 truncate text-[13px] font-medium">{board.title.replace(/^IMS: /, "")}</span>
                <span className="hidden truncate text-xs text-fg-muted xl:block">
                  {board.description}
                </span>
              </div>
              <iframe
                key={`${board.uid}-${theme}`}
                title={board.title}
                src={`${withBase(board.url)}?orgId=1&kiosk&theme=${theme}`}
                className="block h-[calc(100vh-17rem)] min-h-[560px] w-full border-0 bg-bg"
              />
            </Card>
          )}

          <Card>
            <CardHeader
              title="Scrape targets"
              description="Every metrics endpoint Prometheus reads. All of them listen on 127.0.0.1 only."
            />
            {targets.length === 0 ? (
              <p className="px-4 py-4 text-[13px] text-fg-muted">
                {st.prometheus.up
                  ? "Prometheus has no targets yet: deploy the IMS to write its configuration."
                  : "Prometheus is not answering."}
              </p>
            ) : (
              <Table>
                <thead>
                  <tr>
                    <Th>Source</Th>
                    <Th>Endpoint</Th>
                    <Th>State</Th>
                    <Th>Last scrape</Th>
                    <Th>Error</Th>
                  </tr>
                </thead>
                <tbody>
                  {targets.map((t) => (
                    <tr key={t.job + t.instance}>
                      <Td>{targetName(t)}</Td>
                      <Td className="mono text-[12.5px]">{t.instance}</Td>
                      <Td>
                        <Badge
                          tone={
                            t.health === "up"
                              ? "ok"
                              : t.health === "down"
                                ? "err"
                                : "neutral"
                          }
                        >
                          {t.health}
                        </Badge>
                      </Td>
                      <Td className="text-[12.5px] text-fg-muted tabular-nums">
                        {t.last_scrape
                          ? `${fmtRelative(t.last_scrape)} · ${t.duration_ms.toFixed(0)} ms`
                          : "—"}
                      </Td>
                      <Td className="text-[12.5px] text-err">
                        {t.last_error || ""}
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
          </Card>
        </div>
      )}
    </Page>
  );
  // One navbar item per Grafana board; without boards (monitoring off, Grafana down) just the page.
  return boards.length > 0 ? (
    <SectionLayout id="dashboards" title="Dashboards" sections={boards} current={board?.uid ?? ""} onSelect={setChosen}>
      {body}
    </SectionLayout>
  ) : (
    body
  );
}
