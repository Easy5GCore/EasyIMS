import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import {
  Clock,
  Download,
  Plus,
  ShieldCheck,
  Trash2,
  Upload,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { ComponentHistoryButton } from "@/components/config/HistoryDialog";
import { OSUpdatesCard } from "@/components/system/OSUpdates";
import { OSSettingsTab } from "@/components/system/OSSettings";
import { PageDrafts } from "@/components/layout/PageDrafts";
import { AuditHistoryButton } from "@/components/history/AuditHistory";
import { describeSystemChange, systemHistoryGroups } from "@/lib/systemhistory";
import { DiagnosticsTab } from "@/components/system/DiagnosticsTab";
import { BackupTab } from "@/components/backup/FullBackups";
import { fmtRelative, fmtTime } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  ErrorBox,
  Field,
  Input,
  PageHeader,
  Segmented,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Textarea,
  Th,
} from "@/components/ui";
import { withBase } from "@/lib/env";
import { useLiveQuery } from "@/lib/live";

type Tab = "time" | "host" | "os" | "tls" | "diag" | "backup";
const tabs: Tab[] = ["time", "host", "os", "tls", "diag", "backup"];

/** validateSystemSearch keeps a known tab (/system?tab=backup), so docs and other pages can link to it. */
export function validateSystemSearch(s: Record<string, unknown>): {
  tab?: Tab;
} {
  return typeof s.tab === "string" && tabs.includes(s.tab as Tab)
    ? { tab: s.tab as Tab }
    : {};
}
type TimeSettings = Schemas["TimeSettings"];

function fmtOffset(s?: number) {
  if (s === undefined) return "—";
  const a = Math.abs(s);
  const sign = s >= 0 ? "+" : "−";
  if (a < 1e-3) return `${sign}${(a * 1e6).toFixed(0)} µs`;
  if (a < 1) return `${sign}${(a * 1e3).toFixed(2)} ms`;
  return `${sign}${a.toFixed(3)} s`;
}

const sourceState: Record<
  string,
  { label: string; tone: "ok" | "info" | "neutral" | "warn" | "err" }
> = {
  "*": { label: "selected", tone: "ok" },
  "+": { label: "combined", tone: "info" },
  "-": { label: "not combined", tone: "neutral" },
  "?": { label: "unusable", tone: "warn" },
  x: { label: "falseticker", tone: "err" },
  "~": { label: "too variable", tone: "warn" },
};

/**
 * CoreTimeCard: the linked EasyOpen5GS core's NTP service as this host's
 * preferred time source (on by default), with how chrony sees it now.
 */
function CoreTimeCard({ data, write }: { data: Schemas["HostTime"] | undefined; write: boolean }) {
  const qc = useQueryClient();
  const set = useMutation({
    mutationFn: (on: boolean) => unwrap(api.PUT("/system/time/core", { body: { on } })),
    onSuccess: (d) => qc.setQueryData(["host-time"], d),
  });
  const c = data?.core;
  if (!c) return null;
  const used = (data?.state.sources ?? []).filter((x) => c.servers.includes(x.address));
  const status = !c.linked
    ? { tone: "neutral" as const, text: "Not Linked" }
    : !c.on
      ? { tone: "neutral" as const, text: "Off" }
      : c.servers.length === 0
        ? { tone: "warn" as const, text: "Core Serves No NTP" }
        : used.some((x) => x.state === "*")
          ? { tone: "ok" as const, text: "In Use" }
          : used.length
            ? { tone: "info" as const, text: "Reachable" }
            : { tone: "warn" as const, text: "Waiting for chrony" };
  return (
    <Card>
      <CardHeader
        title="Time From EasyOpen5GS"
        description="This host takes its time from the linked core's NTP service, so the core and the IMS stamp calls, records and traces from one clock. While it is in use, Ubuntu's NTS pools are set aside (they come back when it stops) and any servers below stay as fallback. Both nodes of a pair follow this switch."
        actions={<Badge tone={status.tone}>{status.text}</Badge>}
      />
      <div className="space-y-3 px-4 py-4 text-[13px]">
        <label className="flex items-center gap-2">
          <Switch checked={c.on} disabled={!write || !c.linked || set.isPending} onCheckedChange={(v) => set.mutate(v)} label="Use the core's NTP" />
          Use the Core's NTP Service
        </label>
        <div>
          <span className="text-fg-muted">Core NTP Servers: </span>
          {c.servers.length ? <span className="mono">{c.servers.join(", ")}</span> : <span className="text-fg-muted">{c.linked ? "None (the core has no NTP service address, or is older)" : "Not Linked"}</span>}
        </div>
        {set.error && <ErrorBox error={set.error} />}
      </div>
    </Card>
  );
}

function TimeTab({ write }: { write: boolean }) {
  const qc = useQueryClient();
  const q = useLiveQuery({
    topic: "status:host-time",
    queryKey: ["host-time"],
    queryFn: () => unwrap(api.GET("/system/time")),
    refetchInterval: 5000,
  });
  const [draft, setDraft] = useState<TimeSettings>();
  const [allowText, setAllowText] = useState("");
  useEffect(() => {
    if (q.data && !draft) {
      setDraft(q.data.settings);
      setAllowText(q.data.settings.allow.join("\n"));
    }
  }, [q.data, draft]);
  const save = useMutation({
    mutationFn: (t: TimeSettings) =>
      unwrap(api.PUT("/system/time", { body: t })),
    onSuccess: (d) => {
      qc.setQueryData(["host-time"], d);
      setDraft(d.settings);
      setAllowText(d.settings.allow.join("\n"));
    },
  });
  const st = q.data?.state;
  const tr = st?.tracking;
  if (q.isPending || !draft)
    return q.error ? <ErrorBox error={q.error} /> : <Spinner />;
  const dirty =
    JSON.stringify({
      ...draft,
      allow: allowText.split(/\s+/).filter(Boolean),
    }) !== JSON.stringify(q.data?.settings);
  const setServer = (
    i: number,
    patch: Partial<TimeSettings["servers"][number]>,
  ) =>
    setDraft({
      ...draft,
      servers: draft.servers.map((s, j) => (j === i ? { ...s, ...patch } : s)),
    });

  return (
    <div className="space-y-5">
      <Card>
        <CardHeader
          title="Clock"
          actions={
            <Badge tone={st?.synchronized ? "ok" : "warn"}>
              {st?.chrony_active
                ? st.synchronized
                  ? "Synchronized"
                  : "Not synchronized"
                : "chrony stopped"}
            </Badge>
          }
        />
        <dl className="grid grid-cols-2 gap-x-6 gap-y-3 px-4 py-4 text-[13px]">
          <div>
            <dt className="text-fg-muted">Reference</dt>
            <dd className="mono text-[12.5px]">{tr?.reference || "—"}</dd>
          </div>
          <div>
            <dt className="text-fg-muted">Stratum</dt>
            <dd>{tr?.stratum ?? "—"}</dd>
          </div>
          <div>
            <dt className="text-fg-muted">Offset</dt>
            <dd className="tabular-nums">{fmtOffset(tr?.offset)}</dd>
          </div>
          <div>
            <dt className="text-fg-muted">RMS offset</dt>
            <dd className="tabular-nums">{fmtOffset(tr?.rms_offset)}</dd>
          </div>
          <div>
            <dt className="text-fg-muted">Frequency</dt>
            <dd className="tabular-nums">
              {tr ? `${tr.frequency.toFixed(3)} ppm` : "—"}
            </dd>
          </div>
          <div>
            <dt className="text-fg-muted">Leap status</dt>
            <dd>{tr?.leap || "—"}</dd>
          </div>
          <div>
            <dt className="text-fg-muted">Timezone</dt>
            <dd>{st?.timezone}</dd>
          </div>
          <div>
            <dt className="text-fg-muted">Last update</dt>
            <dd>{tr?.ref_time ? fmtRelative(tr.ref_time) : "—"}</dd>
          </div>
        </dl>
        <Table>
          <thead>
            <tr>
              <Th>Source</Th>
              <Th>State</Th>
              <Th className="text-right">Stratum</Th>
              <Th className="text-right">Offset</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {(st?.sources ?? []).map((s) => {
              const ss = sourceState[s.state] ?? {
                label: s.state,
                tone: "neutral" as const,
              };
              return (
                <tr key={s.address}>
                  <Td>
                    <div className="text-[12.5px]">{s.name}</div>
                    {s.name !== s.address && (
                      <div className="mono text-[11.5px] text-fg-muted">
                        {s.address}
                      </div>
                    )}
                  </Td>
                  <Td>
                    <Badge tone={ss.tone}>{ss.label}</Badge>
                  </Td>
                  <Td className="text-right tabular-nums">{s.stratum}</Td>
                  <Td className="text-right tabular-nums">
                    {fmtOffset(s.offset)}
                  </Td>
                  <Td>{s.nts && <Badge tone="accent">NTS</Badge>}</Td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      </Card>

      <CoreTimeCard data={q.data} write={write} />

      <Card>
        <CardHeader
          title="Time sources"
          description="Written to chrony's sources.d and conf.d. chrony checks the configuration first and the previous one comes back if it doesn't start."
          actions={<ComponentHistoryButton component="chrony" title="Host time (chrony)" />}
        />
        <div className="space-y-4 px-4 py-4">
          <label className="flex items-center gap-2 text-[13px]">
            <Switch
              checked={draft.ubuntu_pools}
              disabled={!write || st?.ubuntu_pools_parked_for_core}
              onCheckedChange={(v) => setDraft({ ...draft, ubuntu_pools: v })}
              label="Ubuntu NTS pools"
            />
            Use Ubuntu's NTS pools (ntp.ubuntu.com)
            {st?.ubuntu_pools_parked_for_core && (
              <span className="text-fg-muted">
                (Set Aside While This Host Takes Its Time From EasyOpen5GS)
              </span>
            )}
          </label>
          <div className="space-y-2">
            {draft.servers.map((s, i) => (
              <div key={i} className="flex flex-wrap items-center gap-3">
                <Input
                  className="mono w-64"
                  value={s.host}
                  disabled={!write}
                  placeholder="time.example.net or 10.0.0.1"
                  onChange={(e) => setServer(i, { host: e.target.value })}
                />
                <label className="flex items-center gap-1.5 text-[12.5px]">
                  <Switch
                    checked={s.pool}
                    disabled={!write}
                    onCheckedChange={(v) => setServer(i, { pool: v })}
                    label="Pool"
                  />
                  Pool
                </label>
                <label className="flex items-center gap-1.5 text-[12.5px]">
                  <Switch
                    checked={s.nts}
                    disabled={!write}
                    onCheckedChange={(v) => setServer(i, { nts: v })}
                    label="NTS"
                  />
                  NTS
                </label>
                <label className="flex items-center gap-1.5 text-[12.5px]">
                  <Switch
                    checked={s.prefer}
                    disabled={!write}
                    onCheckedChange={(v) => setServer(i, { prefer: v })}
                    label="Prefer"
                  />
                  Prefer
                </label>
                {write && (
                  <Button
                    size="icon"
                    variant="ghost"
                    title="Remove"
                    onClick={() =>
                      setDraft({
                        ...draft,
                        servers: draft.servers.filter((_, j) => j !== i),
                      })
                    }
                  >
                    <Trash2 className="size-3.5" />
                  </Button>
                )}
              </div>
            ))}
            {write && (
              <Button
                size="sm"
                onClick={() =>
                  setDraft({
                    ...draft,
                    servers: [
                      ...draft.servers,
                      { host: "", pool: false, nts: false, prefer: false },
                    ],
                  })
                }
              >
                <Plus className="size-3.5" /> Add server
              </Button>
            )}
          </div>
          <Field
            label="Serve time to"
            hint="Networks (one per line) that may use this host as their NTP server, for example the RAN. Leave empty to serve no one."
          >
            <Textarea
              className="mono"
              rows={3}
              disabled={!write}
              value={allowText}
              onChange={(e) => setAllowText(e.target.value)}
            />
          </Field>
          <Field
            label="Keep serving when no source is reachable"
            hint="chrony's local stratum: the host keeps answering from its own clock at this stratum. 0 turns it off."
          >
            <Input
              type="number"
              min={0}
              max={15}
              className="w-24"
              disabled={!write}
              value={draft.local_stratum}
              onChange={(e) =>
                setDraft({ ...draft, local_stratum: Number(e.target.value) })
              }
            />
          </Field>
          <ErrorBox error={save.error} />
          {write && (
            <div className="flex justify-end gap-2">
              <Button
                disabled={!dirty}
                onClick={() => {
                  setDraft(q.data!.settings);
                  setAllowText(q.data!.settings.allow.join("\n"));
                }}
              >
                Discard
              </Button>
              <Button
                variant="primary"
                disabled={!dirty}
                loading={save.isPending}
                onClick={() =>
                  save.mutate({
                    ...draft,
                    servers: draft.servers.filter((s) => s.host.trim()),
                    allow: allowText.split(/\s+/).filter(Boolean),
                  })
                }
              >
                Apply
              </Button>
            </div>
          )}
        </div>
      </Card>
    </div>
  );
}

function HostTab({ write }: { write: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["host-time"],
    queryFn: () => unwrap(api.GET("/system/time")),
  });
  const tz = useQuery({
    queryKey: ["timezones"],
    queryFn: () => unwrap(api.GET("/system/timezones")),
    staleTime: Infinity,
  });
  const [hostname, setHostname] = useState("");
  const [zone, setZone] = useState("");
  useEffect(() => {
    if (q.data) {
      setHostname(q.data.state.hostname);
      setZone(q.data.state.timezone);
    }
  }, [q.data]);
  const save = useMutation({
    mutationFn: (b: { hostname?: string; timezone?: string }) =>
      unwrap(api.PUT("/system/host", { body: b })),
    onSuccess: (d) => {
      qc.setQueryData(["host-time"], d);
      qc.invalidateQueries({ queryKey: ["system"] });
    },
  });
  if (!q.data) return q.error ? <ErrorBox error={q.error} /> : <Spinner />;
  const changed = {
    ...(hostname !== q.data.state.hostname ? { hostname } : {}),
    ...(zone !== q.data.state.timezone ? { timezone: zone } : {}),
  };
  return (
    <div className="space-y-4">
    <Card className="max-w-2xl">
      <CardHeader title="Host" />
      <div className="space-y-4 px-4 py-4">
        <Field
          label="Hostname"
          hint="The host's own name (not the IMS domain). Ubuntu's 127.0.1.1 line in /etc/hosts follows it."
        >
          <Input
            className="mono"
            value={hostname}
            disabled={!write}
            onChange={(e) => setHostname(e.target.value)}
          />
        </Field>
        <Field
          label="Timezone"
          hint="Logs and the GUI show times in it; SIP and Diameter use UTC regardless."
        >
          <Select
            value={zone}
            disabled={!write}
            onChange={(e) => setZone(e.target.value)}
          >
            {(tz.data ?? [zone]).map((z) => (
              <option key={z} value={z}>
                {z}
              </option>
            ))}
          </Select>
        </Field>
        <ErrorBox error={save.error} />
        {write && (
          <div className="flex justify-end">
            <Button
              variant="primary"
              disabled={Object.keys(changed).length === 0}
              loading={save.isPending}
              onClick={() => save.mutate(changed)}
            >
              Apply
            </Button>
          </div>
        )}
      </div>
    </Card>
    <OSUpdatesCard />
    </div>
  );
}

function CertCard({
  title,
  c,
  actions,
}: {
  title: string;
  c: Schemas["CertInfo"];
  actions?: React.ReactNode;
}) {
  const days = Math.floor(
    (new Date(c.not_after).getTime() - Date.now()) / 86_400_000,
  );
  return (
    <Card>
      <CardHeader title={title} actions={actions} />
      <dl className="grid gap-x-6 gap-y-2.5 px-4 py-4 text-[13px] sm:grid-cols-2">
        <div>
          <dt className="text-fg-muted">Subject</dt>
          <dd className="mono text-[12.5px]">{c.subject}</dd>
        </div>
        <div>
          <dt className="text-fg-muted">Issuer</dt>
          <dd className="mono text-[12.5px]">{c.issuer}</dd>
        </div>
        {(c.dns_names.length > 0 || c.ips.length > 0) && (
          <div className="sm:col-span-2">
            <dt className="text-fg-muted">Names</dt>
            <dd className="mono text-[12.5px]">
              {[...c.dns_names, ...c.ips].join(", ")}
            </dd>
          </div>
        )}
        <div>
          <dt className="text-fg-muted">Valid until</dt>
          <dd className={days < 30 ? "text-warn" : ""}>
            {fmtTime(c.not_after)} ({days} days)
          </dd>
        </div>
        <div>
          <dt className="text-fg-muted">Source</dt>
          <dd>
            <Badge tone={c.source === "self-signed" ? "warn" : "ok"}>
              {c.source === "internal-ca" ? "appliance CA" : c.source}
            </Badge>
          </dd>
        </div>
        <div className="sm:col-span-2">
          <dt className="text-fg-muted">SHA-256 fingerprint</dt>
          <dd className="mono break-all text-[11.5px]">{c.fingerprint}</dd>
        </div>
      </dl>
    </Card>
  );
}

function TLSTab({ write }: { write: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["tls"],
    queryFn: () => unwrap(api.GET("/system/tls")),
  });
  const [names, setNames] = useState("");
  const [ips, setIPs] = useState("");
  const [cert, setCert] = useState("");
  const [key, setKey] = useState("");
  useEffect(() => {
    if (q.data && !names && !ips) {
      const c = q.data.certificate;
      setNames(
        (c.source === "internal-ca"
          ? c.dns_names
          : q.data.suggested_names
        ).join("\n"),
      );
      setIPs(
        (c.source === "internal-ca" ? c.ips : q.data.suggested_ips).join("\n"),
      );
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [q.data]);
  const done = (d: Schemas["TLSState"]) => qc.setQueryData(["tls"], d);
  const issue = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/system/tls/issue", {
          body: {
            dns_names: names.split(/\s+/).filter(Boolean),
            ips: ips.split(/\s+/).filter(Boolean),
          },
        }),
      ),
    onSuccess: done,
  });
  const upload = useMutation({
    mutationFn: () =>
      unwrap(api.PUT("/system/tls", { body: { certificate: cert, key } })),
    onSuccess: (d) => {
      setKey("");
      setCert("");
      done(d);
    },
  });
  if (!q.data) return q.error ? <ErrorBox error={q.error} /> : <Spinner />;
  const d = q.data;
  return (
    <div className="space-y-5">
      <div className="space-y-5">
        <CertCard
          title="Certificate the GUI is served with"
          c={d.certificate}
        />
        <CertCard
          title="Appliance CA"
          c={d.ca}
          actions={
            <a href={withBase("/api/v1/system/tls/ca.pem")} download>
              <Button size="sm">
                <Download className="size-3.5" /> Download CA
              </Button>
            </a>
          }
        />
        <Callout tone="info">
          Install the appliance CA as trusted in your browser or OS once;
          certificates it issues are then trusted without warnings, and EasyIMS
          renews them before they expire.
        </Callout>
      </div>
      {write && (
        <div className="space-y-5">
          <Card>
            <CardHeader
              title="Issue from the appliance CA"
              description="Names and addresses you reach the GUI by, one per line. Served immediately; no restart."
            />
            <div className="grid gap-4 px-4 py-4 sm:grid-cols-2">
              <Field label="DNS names">
                <Textarea
                  className="mono"
                  rows={4}
                  value={names}
                  onChange={(e) => setNames(e.target.value)}
                />
              </Field>
              <Field label="IP addresses">
                <Textarea
                  className="mono"
                  rows={4}
                  value={ips}
                  onChange={(e) => setIPs(e.target.value)}
                />
              </Field>
              <div className="sm:col-span-2">
                <ErrorBox error={issue.error} />
                <div className="flex justify-end">
                  <Button
                    variant="primary"
                    loading={issue.isPending}
                    onClick={() => issue.mutate()}
                  >
                    <ShieldCheck className="size-3.5" /> Issue certificate
                  </Button>
                </div>
              </div>
            </div>
          </Card>
          <Card>
            <CardHeader
              title="Upload your own"
              description="PEM certificate (then any intermediates) and its private key. The key is stored on the host only and never shown again."
            />
            <div className="space-y-4 px-4 py-4">
              <Field label="Certificate chain">
                <Textarea
                  className="mono text-[11.5px]"
                  rows={5}
                  value={cert}
                  onChange={(e) => setCert(e.target.value)}
                  placeholder="-----BEGIN CERTIFICATE-----"
                />
              </Field>
              <Field label="Private key">
                <Textarea
                  className="mono text-[11.5px]"
                  rows={4}
                  value={key}
                  onChange={(e) => setKey(e.target.value)}
                  placeholder="-----BEGIN PRIVATE KEY-----"
                />
              </Field>
              <ErrorBox error={upload.error} />
              <div className="flex justify-end">
                <Button
                  variant="primary"
                  disabled={!cert || !key}
                  loading={upload.isPending}
                  onClick={() => upload.mutate()}
                >
                  <Upload className="size-3.5" /> Install
                </Button>
              </div>
            </div>
          </Card>
        </div>
      )}
    </div>
  );
}

export function SystemPage() {
  const can = useCan();
  const write = can("system.write");
  const backups = can("backup.full");
  // Diagnostics needs diag.run (admin and operator).
  const diag = can("diag.run");
  const search = useSearch({ strict: false }) as { tab?: Tab };
  const navigate = useNavigate();
  const tab: Tab =
    search.tab &&
    (search.tab !== "backup" || backups) &&
    (search.tab !== "diag" || diag)
      ? search.tab
      : "time";
  const setTab = (t: Tab) =>
    void navigate({
      to: "/system",
      search: t === "time" ? {} : { tab: t },
      replace: true,
    });
  return (
    <Page wide>
      <PageHeader
        icon={<Clock className="size-4.5" />}
        title="System"
        description="Host settings EasyIMS owns besides the network: time, hostname and timezone, storage, swap, kernel parameters and SSH access, the GUI's certificate, diagnostics (ping, traceroute, packet capture, support bundle), and backups."
        actions={
          <>
          <AuditHistoryButton
            title="System history"
            description="Every change made on this page, newest first, from the audit log: the hostname, the operating system settings (swap, kernel parameters, SSH access, storage, updates, shutdown), the GUI's certificate and backups. These settings keep no earlier versions, so there is nothing to roll back to here; change them again on their tab."
            groups={systemHistoryGroups}
            initial={tab}
            describe={describeSystemChange}
          />
          <Segmented
            value={tab}
            onChange={setTab}
            options={[
              { value: "time", label: "Time" },
              { value: "host", label: "Host" },
              { value: "os", label: "Operating system" },
              { value: "tls", label: "Certificate" },
              ...(diag ? [{ value: "diag" as const, label: "Diagnostics" }] : []),
              ...(backups
                ? [{ value: "backup" as const, label: "Backup & restore" }]
                : []),
            ]}
          />
          </>
        }
      />
      {tab === "time" && <TimeTab write={write} />}
      {tab === "host" && <HostTab write={write} />}
      {tab === "os" && (
        <PageDrafts writable={write}>
          <OSSettingsTab write={write} />
        </PageDrafts>
      )}
      {tab === "tls" && <TLSTab write={write} />}
      {tab === "diag" && <DiagnosticsTab />}
      {tab === "backup" && <BackupTab />}
    </Page>
  );
}
