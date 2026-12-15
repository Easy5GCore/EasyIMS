import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { DatabaseBackup, FileCog, Gauge, ListChecks } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtBytes, fmtDuration, fmtRelative } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Card,
  CardHeader,
  Empty,
  ErrorBox,
  PageHeader,
} from "@/components/ui";
import { jobStatusLabel, jobTone } from "@/components/config/JobProgress";
import { AccessSection } from "@/components/overview/AccessCard";
import { Activity } from "@/components/overview/Activity";
import { Functions } from "@/components/overview/Functions";
import { Kpis } from "@/components/overview/Kpis";
import { Cell, N, Split, SplitCard } from "@/components/overview/parts";

function Meter({ value, max }: { value: number; max: number }) {
  const pct = max > 0 ? Math.min(100, (value / max) * 100) : 0;
  const tone = pct > 90 ? "bg-err" : pct > 75 ? "bg-warn" : "bg-accent";
  return (
    <div className="h-1.5 w-full overflow-hidden rounded-full bg-surface-3">
      <div className={`h-full ${tone}`} style={{ width: `${pct}%` }} />
    </div>
  );
}

export function OverviewPage() {
  const can = useCan();
  const sys = useQuery({
    queryKey: ["system"],
    queryFn: () => unwrap(api.GET("/system")),
    enabled: can("system.read"),
    refetchInterval: 10_000,
  });
  const jobs = useQuery({
    queryKey: ["jobs", "recent"],
    queryFn: () =>
      unwrap(api.GET("/jobs", { params: { query: { limit: 8 } } })),
    enabled: can("jobs.read"),
    refetchInterval: 10_000,
  });
  const changes = useQuery({
    queryKey: ["changes", "recent"],
    queryFn: () =>
      unwrap(api.GET("/config/changes", { params: { query: { limit: 8 } } })),
    enabled: can("config.read"),
  });

  const backup = useQuery({
    queryKey: ["backup-status"],
    queryFn: () => unwrap(api.GET("/backup/status")),
    enabled: can("backup.full"),
    refetchInterval: 60_000,
  });
  const bs = backup.data;
  const h = sys.data?.host;
  const memUsed = h ? h.mem_total - h.mem_available : 0;

  return (
    <Page>
      <PageHeader
        icon={<Gauge className="size-4.5" />}
        title="Overview"
        description="Health of the IMS services on this host."
      />
      <ErrorBox error={sys.error} className="mb-4" />

      <Kpis />
      <AccessSection />
      <Activity />
      <Functions />

      <SplitCard
        className="mb-4"
        icon={<Gauge />}
        title="Host"
        link={
          bs ? undefined : (
            <Link
              to="/system"
              className="text-[12px] text-accent hover:underline"
            >
              System
            </Link>
          )
        }
      >
        <Split className="grid-cols-2 xl:grid-cols-4">
          <Cell
            label="Load"
            value={h ? h.load1.toFixed(2) : "—"}
            muted={!h}
            sub={
              h ? (
                <>
                  <N>{h.cpus}</N> CPUs · {h.load5.toFixed(2)} /{" "}
                  {h.load15.toFixed(2)}
                </>
              ) : undefined
            }
            tip="The host's load average over 1 minute (big number), then 5 and 15 minutes, and its CPU count: a load near the CPU count is a fully busy host."
          />
          <Cell
            label="Memory"
            value={h ? fmtBytes(memUsed) : "—"}
            muted={!h}
            sub={
              h ? (
                <div className="mt-1.5">
                  <Meter value={memUsed} max={h.mem_total} />
                </div>
              ) : undefined
            }
            tip={
              h
                ? `Memory in use (total less what the kernel reports as available) of ${fmtBytes(h.mem_total)}.`
                : "Memory in use."
            }
            to={
              h ? (
                <span className="text-[12px] text-fg-muted">
                  of {fmtBytes(h.mem_total)}
                </span>
              ) : undefined
            }
          />
          <Cell
            label="Uptime"
            value={h ? fmtDuration(h.uptime_seconds) : "—"}
            muted={!h}
            sub={h ? h.kernel : undefined}
            tip="How long the host has been up since its last boot, and its kernel."
          />
          {bs ? (
            <Link to="/system" search={{ tab: "backup" }} className="contents">
              <Cell
                label="Last good backup"
                value={bs.last_good ? fmtRelative(bs.last_good) : "never"}
                tone={bs.attention ? "warn" : "neutral"}
                icon={<DatabaseBackup />}
                sub={
                  bs.attention ? (
                    <span className="text-warn">
                      {bs.problems.length === 1
                        ? bs.problems[0]
                        : `${bs.problems.length} problems`}
                    </span>
                  ) : bs.kinds.some((k) => k.enabled) ? (
                    "scheduled"
                  ) : (
                    "no schedule"
                  )
                }
                tip="When the last backup that finished successfully ended, and whether backups are scheduled. Select to open Backup."
              />
            </Link>
          ) : (
            <Cell
              label="Disk"
              value="—"
              muted
              sub="not reported"
              tip="The host doesn't report disk use."
            />
          )}
        </Split>
      </SplitCard>

      <div className="grid items-start gap-4 xl:grid-cols-2">
        {can("jobs.read") && (
          <Card>
            <CardHeader
              title="Recent jobs"
              actions={
                <Link
                  to="/jobs"
                  className="text-[12.5px] text-accent hover:underline"
                >
                  All jobs
                </Link>
              }
            />
            <ul className="divide-y divide-line/70">
              {(jobs.data ?? []).map((j) => (
                <li key={j.id}>
                  <Link
                    to="/jobs/$id"
                    params={{ id: String(j.id) }}
                    className="flex items-center gap-3 px-4 py-2 hover:bg-surface-2/60"
                  >
                    <ListChecks className="size-3.5 text-fg-subtle" />
                    <span className="min-w-0 flex-1 truncate text-[13px]">
                      {j.title}
                    </span>
                    <Badge tone={jobTone(j.status)}>
                      {jobStatusLabel[j.status] ?? j.status}
                    </Badge>
                    <span className="w-16 text-right text-[11.5px] text-fg-subtle">
                      {fmtRelative(j.created_at)}
                    </span>
                  </Link>
                </li>
              ))}
              {jobs.data?.length === 0 && <Empty title="No jobs yet" />}
            </ul>
          </Card>
        )}
        {can("config.read") && (
          <Card>
            <CardHeader title="Configuration changes" />
            <ul className="divide-y divide-line/70">
              {(changes.data ?? []).map((ch) => (
                <li key={ch.id} className="flex items-center gap-3 px-4 py-2">
                  <FileCog className="size-3.5 text-fg-subtle" />
                  <Link
                    to="/config/$component"
                    params={{ component: ch.component }}
                    className="text-[13px] hover:text-accent"
                  >
                    {ch.component}
                  </Link>
                  <span className="min-w-0 flex-1 truncate text-[12px] text-fg-muted">
                    {[ch.author_name, ch.reason].filter(Boolean).join(" · ")}
                  </span>
                  {/* "deployed": written by the IMS deploy, PSTN and address workflows; a failed job's status otherwise. */}
                  <Badge
                    tone={
                      ch.status === "applied" || ch.status === "deployed"
                        ? "ok"
                        : "err"
                    }
                  >
                    {ch.status.replace("_", " ")}
                  </Badge>
                  <span className="w-16 text-right text-[11.5px] text-fg-subtle">
                    {fmtRelative(ch.created_at)}
                  </span>
                </li>
              ))}
              {changes.data?.length === 0 && (
                <Empty title="No changes applied yet" />
              )}
            </ul>
          </Card>
        )}
      </div>
    </Page>
  );
}
