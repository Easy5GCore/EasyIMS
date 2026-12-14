import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  Cpu,
  DatabaseBackup,
  FileCog,
  Gauge,
  HardDrive,
  ListChecks,
  Server,
} from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtBytes, fmtDuration, fmtRelative } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Card,
  CardHeader,
  Dot,
  Empty,
  ErrorBox,
  PageHeader,
  Spinner,
} from "@/components/ui";
import { jobStatusLabel, jobTone } from "@/components/config/JobProgress";
import { serviceLabel, serviceTone, useServices } from "./services";
import { useHealth } from "./health";
import { ImsTraffic } from "@/components/overview/ImsTraffic";
import { TestPhoneCard } from "@/components/testphone/TestPhoneCard";

const nfTone = { ok: "ok", warn: "warn", down: "err", off: "neutral" } as const;

function IMSStrip() {
  const health = useHealth();
  const d = health.data;
  if (health.error) return <ErrorBox error={health.error} className="mb-4" />;
  if (!d) return null;
  const problems = d.functions.flatMap((f) =>
    f.problems.map((p) => `${f.name}: ${p}`),
  );
  return (
    <Card className="mb-4">
      <CardHeader
        title="IMS"
        actions={
          <Link
            to="/health"
            className="text-[12.5px] text-accent hover:underline"
          >
            Details
          </Link>
        }
      />
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2 px-4 py-3">
        {d.functions.map((f) => (
          <span key={f.key} className="flex items-center gap-1.5 text-[13px]">
            <Dot tone={nfTone[f.status]} />
            {f.name}
          </span>
        ))}
      </div>
      {problems.length > 0 && (
        <ul className="space-y-0.5 border-t border-line px-4 py-2.5 text-[12.5px] text-warn">
          {problems.slice(0, 5).map((p) => (
            <li key={p}>{p}</li>
          ))}
        </ul>
      )}
    </Card>
  );
}

function Stat({
  icon,
  label,
  value,
  sub,
}: {
  icon: React.ReactNode;
  label: string;
  value: React.ReactNode;
  sub?: React.ReactNode;
}) {
  return (
    <div className="panel flex items-start gap-3 px-4 py-3.5">
      <div className="mt-0.5 text-fg-subtle">{icon}</div>
      <div className="min-w-0">
        <p className="label-caps">{label}</p>
        <p className="mt-1 text-[18px] font-semibold tabular-nums tracking-tight">
          {value}
        </p>
        {sub && <p className="mt-0.5 text-[12px] text-fg-muted">{sub}</p>}
      </div>
    </div>
  );
}

function Meter({ value, max }: { value: number; max: number }) {
  const pct = max > 0 ? Math.min(100, (value / max) * 100) : 0;
  const tone = pct > 90 ? "bg-err" : pct > 75 ? "bg-warn" : "bg-accent";
  return (
    <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-surface-3">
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
  const services = useServices();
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
  const svc = (services.data ?? []).filter((s) => s.load_state !== "not-found");
  const failing = svc.filter((s) => s.active_state === "failed");
  const active = svc.filter((s) => s.active_state === "active").length;
  const memUsed = h ? h.mem_total - h.mem_available : 0;

  return (
    <Page>
      <PageHeader
        icon={<Gauge className="size-4.5" />}
        title="Overview"
        description="Health of the IMS services on this host."
      />
      <ErrorBox error={sys.error} className="mb-4" />

      <ImsTraffic />
      {can("services.read") && <IMSStrip />}
      <TestPhoneCard className="mb-4" />

      <div
        className={
          bs
            ? "grid gap-3 sm:grid-cols-2 xl:grid-cols-5"
            : "grid gap-3 sm:grid-cols-2 xl:grid-cols-4"
        }
      >
        <Stat
          icon={<Server className="size-4" />}
          label="Services"
          value={
            services.isLoading ? (
              <Spinner />
            ) : (
              <span>
                {active}
                <span className="text-fg-subtle">/{svc.length}</span>
              </span>
            )
          }
          sub={
            failing.length ? (
              <span className="text-err">{failing.length} failed</span>
            ) : (
              "running"
            )
          }
        />
        <Stat
          icon={<Cpu className="size-4" />}
          label="Load"
          value={h ? h.load1.toFixed(2) : "—"}
          sub={
            h
              ? `${h.cpus} CPUs · ${h.load5.toFixed(2)} / ${h.load15.toFixed(2)}`
              : undefined
          }
        />
        <div className="panel px-4 py-3.5">
          <div className="flex items-start gap-3">
            <HardDrive className="mt-0.5 size-4 text-fg-subtle" />
            <div className="min-w-0 flex-1">
              <p className="label-caps">Memory</p>
              <p className="mt-1 text-[18px] font-semibold tabular-nums tracking-tight">
                {h ? fmtBytes(memUsed) : "—"}
              </p>
              <p className="mt-0.5 text-[12px] text-fg-muted">
                {h ? `of ${fmtBytes(h.mem_total)}` : ""}
              </p>
              {h && <Meter value={memUsed} max={h.mem_total} />}
            </div>
          </div>
        </div>
        <Stat
          icon={<Gauge className="size-4" />}
          label="Uptime"
          value={h ? fmtDuration(h.uptime_seconds) : "—"}
          sub={h ? h.kernel : undefined}
        />
        {bs && (
          <Link to="/system" search={{ tab: "backup" }} className="contents">
            <Stat
              icon={<DatabaseBackup className="size-4" />}
              label="Last good backup"
              value={bs.last_good ? fmtRelative(bs.last_good) : "never"}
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
            />
          </Link>
        )}
      </div>

      <div className="mt-4 space-y-4">
        <Card>
          <CardHeader
            title="Services"
            actions={
              <Link
                to="/services"
                className="text-[12.5px] text-accent hover:underline"
              >
                Manage
              </Link>
            }
          />
          {services.error ? (
            <ErrorBox error={services.error} className="m-4" />
          ) : (
            <ul className="divide-y divide-line/70">
              {svc.map((s) => (
                <li key={s.name} className="flex items-center gap-3 px-4 py-2">
                  <Dot tone={serviceTone(s)} />
                  <span className="min-w-0 flex-1 truncate text-[13px]">
                    {s.title && s.title !== "EasyIMS" ? `${s.title} · ` : ""}
                    <span className="mono text-[12px] text-fg-muted">
                      {s.name}
                    </span>
                  </span>
                  <Badge tone={serviceTone(s)}>{serviceLabel(s)}</Badge>
                </li>
              ))}
              {!svc.length && !services.isLoading && (
                <Empty title="No services reported" />
              )}
            </ul>
          )}
        </Card>

        <div className="space-y-4">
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
                    <Badge tone={ch.status === "applied" || ch.status === "deployed" ? "ok" : "err"}>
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
      </div>
    </Page>
  );
}
