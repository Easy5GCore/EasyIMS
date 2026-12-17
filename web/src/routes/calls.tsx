// Call records and usage reports (ADR-0036): every call the IMS handled,
// filtered and paged with a CSV export, and usage totals per day, per
// subscriber, top callers and PSTN minutes per carrier. Logic and texts in
// lib/callrecords.
import { Fragment, useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  BarChart3,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Download,
  Info,
  PhoneCall,
  RefreshCw,
  Save,
  Video,
  X,
} from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { AccessBadges } from "@/components/AccessBadge";
import { DeviceLabel } from "@/components/DeviceLabel";
import type { DeviceInfo } from "@/lib/devices";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import {
  ACCESS,
  accessLabel,
  callQuery,
  DIRECTIONS,
  durationLabel,
  emptyFilter,
  exportHref,
  FIELDS,
  fieldText,
  filterError,
  minutesLabel,
  PAGE_SIZE,
  RESULTS,
  RETENTION_DAYS,
  retentionError,
  usageRange,
  type CallFilter,
  type CallRecord,
  type CallRecordSettings,
} from "@/lib/callrecords";
import { Page } from "@/components/layout/AppShell";
import { HistoryButton } from "@/components/history/SettingsHistory";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Empty,
  ErrorBox,
  Field,
  Input,
  PageHeader,
  Segmented,
  Select,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";

type TabKey = "records" | "usage";

/** validateCallsSearch: /calls?tab=usage opens a tab (the Overview links there). */
export function validateCallsSearch(s: Record<string, unknown>): { tab?: string } {
  return typeof s.tab === "string" ? { tab: s.tab } : {};
}

export function CallsPage() {
  const can = useCan();
  const search = useSearch({ strict: false }) as { tab?: string };
  const [tab, setTab] = useState<TabKey>(search.tab === "usage" ? "usage" : "records");
  return (
    <Page>
      <PageHeader
        icon={<PhoneCall className="size-4.5" />}
        title="Call records"
        description="Every call the IMS handled: who called whom, when, for how long, how it ended, on which access and carrier. Built from the S-CSCF's accounting and the PSTN gateway, kept after the SIP trace has forgotten the call."
      />
      {!can("cdr.read") ? (
        <Callout tone="info" title="Call records need the call-records permission">
          Call records name callers and the numbers they called: reading them needs a role with cdr.read.
        </Callout>
      ) : (
        <>
          <div className="mb-4 flex justify-center">
            <Segmented<TabKey>
              value={tab}
              onChange={setTab}
              options={[
                { value: "records", label: <><PhoneCall className="size-3.5" /> Records</> },
                { value: "usage", label: <><BarChart3 className="size-3.5" /> Usage reports</> },
              ]}
            />
          </div>
          {tab === "records" ? <Records canExport={can("cdr.export")} admin={can("system.write")} /> : <UsageReports />}
        </>
      )}
    </Page>
  );
}

function ResultBadge({ r }: { r: CallRecord }) {
  const info = RESULTS[r.result];
  return (
    <Badge tone={info?.tone ?? "neutral"} title={info?.text}>
      {info?.label ?? r.result}
    </Badge>
  );
}

function Records({ canExport, admin }: { canExport: boolean; admin: boolean }) {
  const qc = useQueryClient();
  const [form, setForm] = useState<CallFilter>(emptyFilter);
  const [filter, setFilter] = useState<CallFilter>(emptyFilter);
  const [offset, setOffset] = useState(0);
  const [open, setOpen] = useState<number>();
  const formErr = filterError(form);

  const q = useQuery({
    queryKey: ["call-records", filter, offset],
    queryFn: () =>
      unwrap(api.GET("/call-records", { params: { query: { ...callQuery(filter), offset, limit: PAGE_SIZE } } })),
    placeholderData: keepPreviousData,
    refetchInterval: 20_000,
  });
  const collect = useMutation({
    mutationFn: () => unwrap(api.POST("/call-records-collect")),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["call-records"] }),
  });
  const apply = () => {
    if (formErr) return;
    setFilter(form);
    setOffset(0);
    setOpen(undefined);
  };
  const clear = () => {
    setForm(emptyFilter());
    setFilter(emptyFilter());
    setOffset(0);
    setOpen(undefined);
  };
  const set = <K extends keyof CallFilter>(k: K, v: CallFilter[K]) => setForm((f) => ({ ...f, [k]: v }));
  const page = q.data;
  const total = page?.total ?? 0;
  const filtered = JSON.stringify(filter) !== JSON.stringify(emptyFilter());

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Calls"
          description="Newest first. Collected from the S-CSCF and the gateway every 20 seconds; a call appears when it is answered or has failed, and gets its end when the hang-up is seen."
          actions={
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                loading={collect.isPending}
                onClick={() => collect.mutate()}
                title="Collect now, instead of within 20 seconds"
              >
                <RefreshCw className="size-3.5" /> Collect now
              </Button>
              {canExport ? (
                <a
                  href={exportHref(filter)}
                  download
                  className="inline-flex h-7 items-center gap-1.5 rounded-md border border-line bg-transparent px-2.5 text-xs font-medium text-fg hover:bg-surface-3"
                  title="Download the calls matching the filter as CSV (at most 100,000, newest first); every download is audited"
                >
                  <Download className="size-3.5" /> Export CSV
                </a>
              ) : (
                <Badge>CSV needs cdr.export</Badge>
              )}
            </div>
          }
        />
        <form
          className="grid grid-cols-2 gap-3 border-b border-line px-4 py-3 md:grid-cols-3 xl:grid-cols-6"
          onSubmit={(e) => {
            e.preventDefault();
            apply();
          }}
        >
          <div className="col-span-2 md:col-span-1 xl:col-span-2">
            <Field label="Number" hint="Part of the calling, called or forwarded-to number">
              <Input
                value={form.number}
                maxLength={64}
                placeholder="e.g. 5550100"
                onChange={(e) => set("number", e.target.value)}
              />
            </Field>
          </div>
          <Field label="From">
            <Input type="date" value={form.from} onChange={(e) => set("from", e.target.value)} />
          </Field>
          <Field label="To (inclusive)">
            <Input type="date" value={form.to} onChange={(e) => set("to", e.target.value)} />
          </Field>
          <Field label="Result">
            <Select value={form.result} onChange={(e) => set("result", e.target.value as CallFilter["result"])}>
              <option value="">Any result</option>
              {Object.entries(RESULTS).map(([k, r]) => (
                <option key={k} value={k}>
                  {r.label}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="Direction">
            <Select value={form.direction} onChange={(e) => set("direction", e.target.value as CallFilter["direction"])}>
              <option value="">Any direction</option>
              {Object.entries(DIRECTIONS).map(([k, d]) => (
                <option key={k} value={k}>
                  {d.label}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="Access network" hint="Either side">
            <Select value={form.access} onChange={(e) => set("access", e.target.value as CallFilter["access"])}>
              <option value="">Any access</option>
              {Object.entries(ACCESS).map(([k, t]) => (
                <option key={k} value={k}>
                  {t}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="Carrier" hint="PSTN carrier id">
            <Input value={form.carrier} maxLength={64} onChange={(e) => set("carrier", e.target.value)} />
          </Field>
          <div className="col-span-2 flex flex-wrap items-end gap-2 md:col-span-2 xl:col-span-4">
            <Button type="submit" variant="primary" size="sm" disabled={!!formErr}>
              Apply filter
            </Button>
            {filtered && (
              <Button type="button" variant="ghost" size="sm" onClick={clear}>
                <X className="size-3.5" /> Clear
              </Button>
            )}
            {formErr && <span className="text-xs text-err">{formErr}</span>}
          </div>
        </form>
        <ErrorBox error={q.error ?? collect.error} className="m-4" />
        {!page ? (
          !q.error && (
            <div className="px-4 py-6">
              <Spinner />
            </div>
          )
        ) : page.records.length === 0 ? (
          <Empty title={filtered ? "No call matches the filter" : "No calls recorded yet"}>
            {filtered
              ? "Change or clear the filter."
              : "Calls appear here once a subscriber makes one. Calls from before this feature was installed are not recorded."}
          </Empty>
        ) : (
          <>
            <Table className="text-[13px]">
              <thead>
                <tr>
                  <Th className="w-6" />
                  <Th title={fieldText("started_at")}>Started</Th>
                  <Th title={fieldText("from")}>From</Th>
                  <Th title={fieldText("to")}>To</Th>
                  <Th title={fieldText("direction")}>Direction</Th>
                  <Th title={fieldText("access_from")}>Access</Th>
                  <Th className="text-right" title={fieldText("duration_s")}>Duration</Th>
                  <Th title={fieldText("result")}>Result</Th>
                </tr>
              </thead>
              <tbody>
                {page.records.map((r) => (
                  <Fragment key={r.id}>
                    <tr
                      className={cn("cursor-pointer hover:bg-surface-2/60", open === r.id && "bg-surface-2/60")}
                      onClick={() => setOpen(open === r.id ? undefined : r.id)}
                      aria-expanded={open === r.id}
                    >
                      <Td className="pr-0 text-fg-muted">
                        {open === r.id ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                      </Td>
                      <Td className="whitespace-nowrap">{fmtTime(r.started_at)}</Td>
                      <Td className="max-w-[12rem]">
                        <div className="mono truncate" title={r.from}>{r.from || "—"}</div>
                        <DeviceLabel devices={q.data?.devices as DeviceInfo[] | undefined ?? []} ids={[r.from]} className="block truncate" />
                      </Td>
                      <Td className="max-w-[12rem]">
                        <div className="mono truncate" title={r.to}>
                          {r.to || "—"}
                          {r.forwarded_to && <span className="text-fg-muted" title="Forwarded to"> → {r.forwarded_to}</span>}
                        </div>
                        <DeviceLabel devices={q.data?.devices as DeviceInfo[] | undefined ?? []} ids={[r.to]} className="block truncate" />
                      </Td>
                      <Td className="whitespace-nowrap">
                        {DIRECTIONS[r.direction]?.label ?? r.direction}
                        {r.carrier && <span className="text-fg-muted"> · {r.carrier}</span>}
                        {r.video && <Video className="ml-1 inline size-3.5 text-fg-muted" aria-label="Video" />}
                      </Td>
                      <Td className="whitespace-nowrap">
                        <AccessBadges list={r.access_from} /> <span className="text-fg-subtle">→</span> <AccessBadges list={r.access_to} />
                      </Td>
                      <Td className="mono text-right whitespace-nowrap">
                        {r.state === "open" ? "in progress" : durationLabel(r.duration_s)}
                      </Td>
                      <Td>
                        <ResultBadge r={r} />
                      </Td>
                    </tr>
                    {open === r.id && (
                      <tr>
                        <td colSpan={8} className="border-b border-line bg-surface-2/40 px-4 py-3">
                          <RecordDetail r={r} />
                        </td>
                      </tr>
                    )}
                  </Fragment>
                ))}
              </tbody>
            </Table>
            <div className="flex flex-wrap items-center justify-end gap-2 px-3 py-2 text-[12.5px] text-fg-muted">
              {q.isFetching && <Spinner />}
              {offset + 1}–{Math.min(offset + PAGE_SIZE, total)} of {total.toLocaleString()}
              <Button
                size="icon"
                variant="ghost"
                disabled={offset === 0}
                onClick={() => {
                  setOffset(Math.max(0, offset - PAGE_SIZE));
                  setOpen(undefined);
                }}
                aria-label="Newer"
              >
                <ChevronLeft className="size-4" />
              </Button>
              <Button
                size="icon"
                variant="ghost"
                disabled={offset + PAGE_SIZE >= total}
                onClick={() => {
                  setOffset(offset + PAGE_SIZE);
                  setOpen(undefined);
                }}
                aria-label="Older"
              >
                <ChevronRight className="size-4" />
              </Button>
            </div>
          </>
        )}
      </Card>
      {page && <Retention settings={page.settings} collector={page.collector} admin={admin} />}
      <FieldGuide />
    </div>
  );
}

/** RecordDetail shows every field of one record, with links to its trace and charging record. */
function RecordDetail({ r }: { r: CallRecord }) {
  const navigate = useNavigate();
  const can = useCan();
  const setup = r.setup_ms != null ? `${(r.setup_ms / 1000).toFixed(0)} s` : "—";
  const rows: [string, React.ReactNode][] = [
    ["call_id", <span className="mono break-all">{r.call_id}</span>],
    ["started_at", fmtTime(r.started_at)],
    ["answered_at", r.answered_at ? fmtTime(r.answered_at) : "—"],
    ["ended_at", r.ended_at ? fmtTime(r.ended_at) : "—"],
    ["setup_ms", setup],
    ["duration_s", durationLabel(r.duration_s)],
    ["direction", DIRECTIONS[r.direction]?.label ?? r.direction],
    ["access_from", accessLabel(r.access_from)],
    ["access_to", accessLabel(r.access_to)],
    ["result", <ResultBadge r={r} />],
    ["sip_code", r.sip_code ? `${r.sip_code} ${r.sip_reason}` : "—"],
    ["forwarded_to", r.forwarded_to || "—"],
    ["voicemail", r.voicemail ? "yes" : "no"],
    ["video", r.video ? "yes" : "no"],
    ["carrier", r.carrier || "—"],
    ["state", r.state],
  ];
  return (
    <div className="space-y-3">
      <dl className="grid grid-cols-1 gap-x-6 gap-y-1.5 text-[13px] sm:grid-cols-2 xl:grid-cols-3">
        {rows.map(([k, v]) => (
          <div key={k} className="flex gap-2" title={fieldText(k)}>
            <dt className="w-28 shrink-0 text-fg-muted">{FIELDS.find((f) => f.key === k)?.label}</dt>
            <dd className="min-w-0">{v}</dd>
          </div>
        ))}
      </dl>
      <div className="flex flex-wrap items-center gap-2">
        {r.trace_id != null ? (
          <Button
            size="sm"
            variant="outline"
            disabled={!can("logs.read")}
            title={can("logs.read") ? "Open the call's SIP trace" : "The SIP trace needs logs.read"}
            onClick={() => void navigate({ to: "/trace/$id", params: { id: String(r.trace_id) } })}
          >
            Open SIP trace
          </Button>
        ) : (
          <span className="text-xs text-fg-muted" title={fieldText("in_trace")}>
            The SIP trace no longer holds this call (or no trace session was running).
          </span>
        )}
        {r.charging_id != null && (
          <Button
            size="sm"
            variant="outline"
            onClick={() => void navigate({ to: "/charging", search: { tab: "records" } })}
            title="The call was charged: find it under Charging, Charged calls, by its Call-ID"
          >
            Charging record
          </Button>
        )}
      </div>
    </div>
  );
}

function Retention({
  settings,
  collector,
  admin,
}: {
  settings: CallRecordSettings;
  collector: { last_run?: string; stored: number; errors: string[] };
  admin: boolean;
}) {
  const qc = useQueryClient();
  const [days, setDays] = useState(String(settings.retention_days));
  const n = Number(days);
  const err = retentionError(n);
  const dirty = n !== settings.retention_days;
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/call-records-settings", { body: { retention_days: n } })),
    onSuccess: () => {
      toast.success("Saved. Older records are removed in the background.");
      void qc.invalidateQueries({ queryKey: ["call-records"] });
    },
  });
  return (
    <Card>
      <CardHeader
        title="Retention"
        description="Records older than this are removed (checked every hour and on save). The CSV export is the way to keep them longer."
        actions={<HistoryButton kind="callrecords" label="Retention history" />}
      />
      <div className="grid grid-cols-1 gap-3 px-4 py-3 sm:grid-cols-2 lg:grid-cols-4">
        <Field label="Keep records for (days)" hint={`${RETENTION_DAYS.min} to ${RETENTION_DAYS.max.toLocaleString()}; default ${RETENTION_DAYS.def}`}>
          <Input
            type="number"
            min={RETENTION_DAYS.min}
            max={RETENTION_DAYS.max}
            value={days}
            disabled={!admin}
            onChange={(e) => setDays(e.target.value)}
          />
        </Field>
        <div className="flex items-start pt-5.5">
          {admin ? (
            <Button variant="primary" size="sm" disabled={!dirty || !!err} loading={save.isPending} onClick={() => save.mutate()}>
              <Save className="size-3.5" /> Save retention
            </Button>
          ) : (
            <Badge>needs system.write to change</Badge>
          )}
        </div>
        <dl className="text-[12.5px] lg:col-span-2">
          <dt className="text-[11.5px] text-fg-muted">Collector</dt>
          <dd>
            {collector.last_run ? `last ran ${fmtRelative(collector.last_run)}` : "not run yet"}: {collector.stored.toLocaleString()} rows read
            {collector.errors.length > 0 && (
              <span className="text-warn">; could not collect: {collector.errors.join(", ")} (see the API log)</span>
            )}
          </dd>
        </dl>
      </div>
      {err && dirty && <p className="px-4 pb-3 text-xs text-err">{err}</p>}
      <ErrorBox error={save.error} className="mx-4 mb-3" />
    </Card>
  );
}

/** FieldGuide explains each field, result and direction (and so each CSV column). */
function FieldGuide() {
  const [open, setOpen] = useState(false);
  return (
    <Card>
      <button
        type="button"
        className="flex w-full items-center gap-2 px-4 py-2.5 text-left text-sm font-medium hover:bg-surface-2/60"
        onClick={() => setOpen((o) => !o)}
        aria-expanded={open}
      >
        <Info className="size-4 text-fg-muted" />
        What the fields and results mean
        {open ? <ChevronDown className="ml-auto size-4" /> : <ChevronRight className="ml-auto size-4" />}
      </button>
      {open && (
        <div className="grid grid-cols-1 gap-6 border-t border-line px-4 py-3 text-[13px] lg:grid-cols-2">
          <div>
            <p className="label-caps mb-2">Fields (the CSV's columns)</p>
            <dl className="space-y-1.5">
              {FIELDS.map((f) => (
                <div key={f.key}>
                  <dt className="inline font-medium">
                    {f.label} <span className="mono text-[11.5px] text-fg-muted">{f.key}</span>
                  </dt>
                  <dd className="text-fg-muted">{f.text}</dd>
                </div>
              ))}
            </dl>
          </div>
          <div>
            <p className="label-caps mb-2">Results</p>
            <dl className="space-y-1.5">
              {Object.entries(RESULTS).map(([k, r]) => (
                <div key={k}>
                  <dt>
                    <Badge tone={r.tone}>{r.label}</Badge> <span className="mono text-[11.5px] text-fg-muted">{k}</span>
                  </dt>
                  <dd className="text-fg-muted">{r.text}</dd>
                </div>
              ))}
            </dl>
            <p className="label-caps mt-4 mb-2">Directions</p>
            <dl className="space-y-1.5">
              {Object.entries(DIRECTIONS).map(([k, d]) => (
                <div key={k}>
                  <dt className="font-medium">
                    {d.label} <span className="mono text-[11.5px] text-fg-muted">{k}</span>
                  </dt>
                  <dd className="text-fg-muted">{d.text}</dd>
                </div>
              ))}
            </dl>
          </div>
        </div>
      )}
    </Card>
  );
}

/* ---------- Usage reports ---------- */

const PERIODS = [
  { key: "7", label: "Last 7 days", days: 7 },
  { key: "30", label: "Last 30 days", days: 30 },
  { key: "90", label: "Last 90 days", days: 90 },
  { key: "custom", label: "Custom", days: 0 },
];

function UsageReports() {
  const [period, setPeriod] = useState("30");
  const initial = usageRange(30);
  const [from, setFrom] = useState(initial.from);
  const [to, setTo] = useState(initial.to);
  const range = period === "custom" ? { from, to } : usageRange(PERIODS.find((p) => p.key === period)?.days ?? 30);
  const bad = range.from === "" || range.to === "" || range.to < range.from;
  const q = useQuery({
    queryKey: ["call-usage", range],
    enabled: !bad,
    queryFn: () =>
      unwrap(
        api.GET("/call-usage", {
          params: {
            query: {
              from: new Date(`${range.from}T00:00:00Z`).toISOString(),
              to: new Date(new Date(`${range.to}T00:00:00Z`).getTime() + 86_400_000).toISOString(),
            },
          },
        }),
      ),
    refetchInterval: 60_000,
  });
  const u = q.data;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Usage"
          description="Totals over the calls started in the period (days are UTC days). Calls of the built-in test phone are left out."
        />
        <div className="grid grid-cols-2 gap-3 border-b border-line px-4 py-3 md:grid-cols-4">
          <Field label="Period">
            <Select value={period} onChange={(e) => setPeriod(e.target.value)}>
              {PERIODS.map((p) => (
                <option key={p.key} value={p.key}>
                  {p.label}
                </option>
              ))}
            </Select>
          </Field>
          {period === "custom" && (
            <>
              <Field label="From">
                <Input type="date" value={from} onChange={(e) => setFrom(e.target.value)} />
              </Field>
              <Field label="To (inclusive)">
                <Input type="date" value={to} onChange={(e) => setTo(e.target.value)} />
              </Field>
            </>
          )}
          {bad && <span className="self-end text-xs text-err">Choose a From date that is not after To.</span>}
        </div>
        <ErrorBox error={q.error} className="m-4" />
        {!u ? (
          !q.error &&
          !bad && (
            <div className="px-4 py-6">
              <Spinner />
            </div>
          )
        ) : (
          <div className="grid grid-cols-2 gap-3 px-4 py-4 md:grid-cols-3 xl:grid-cols-6">
            <Stat label="Calls" value={u.totals.calls.toLocaleString()} />
            <Stat label="Answered" value={u.totals.answered.toLocaleString()} sub={u.totals.calls ? `${Math.round((100 * u.totals.answered) / u.totals.calls)} %` : undefined} />
            <Stat label="Talk time" value={minutesLabel(u.totals.seconds)} />
            <Stat label="With video" value={u.totals.video.toLocaleString()} />
            <Stat label="Forwarded" value={u.totals.forwarded.toLocaleString()} />
            <Stat label="To voicemail" value={u.totals.voicemail.toLocaleString()} />
          </div>
        )}
      </Card>
      {u && (
        <>
          <Card>
            <CardHeader title="Calls per day" description="Answered calls in the accent colour, the rest in grey; hover a bar for its day." />
            <DayChart days={u.per_day} />
          </Card>
          <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
            <Card>
              <CardHeader title="Top callers" description="The ten numbers that placed the most calls." />
              {u.top_callers.length === 0 ? (
                <Empty title="No calls in the period" />
              ) : (
                <Table className="text-[13px]">
                  <thead>
                    <tr>
                      <Th>Number</Th>
                      <Th className="text-right">Calls</Th>
                      <Th className="text-right">Answered</Th>
                      <Th className="text-right">Talk time</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {u.top_callers.map((c) => (
                      <tr key={c.number}>
                        <Td className="mono">{c.number}</Td>
                        <Td className="text-right">{c.outgoing.toLocaleString()}</Td>
                        <Td className="text-right">{c.answered.toLocaleString()}</Td>
                        <Td className="mono text-right">{minutesLabel(c.seconds_out)}</Td>
                      </tr>
                    ))}
                  </tbody>
                </Table>
              )}
            </Card>
            <Card>
              <CardHeader title="PSTN per carrier" description="Calls to and from the telephone network and their talk time, by the carrier that carried them." />
              {u.pstn.length === 0 ? (
                <Empty title="No PSTN calls in the period" />
              ) : (
                <Table className="text-[13px]">
                  <thead>
                    <tr>
                      <Th>Carrier</Th>
                      <Th className="text-right">Out</Th>
                      <Th className="text-right">In</Th>
                      <Th className="text-right">Answered</Th>
                      <Th className="text-right">Minutes</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {u.pstn.map((c) => (
                      <tr key={c.carrier || "unknown"}>
                        <Td className="mono">{c.carrier || "unknown"}</Td>
                        <Td className="text-right">{c.out.toLocaleString()}</Td>
                        <Td className="text-right">{c.in.toLocaleString()}</Td>
                        <Td className="text-right">{c.answered.toLocaleString()}</Td>
                        <Td className="mono text-right">{minutesLabel(c.seconds)}</Td>
                      </tr>
                    ))}
                  </tbody>
                </Table>
              )}
            </Card>
          </div>
          <Card>
            <CardHeader title="Per subscriber" description="Calls placed and received by each number, the busiest 200 by talk time." />
            {u.per_subscriber.length === 0 ? (
              <Empty title="No calls in the period" />
            ) : (
              <Table className="text-[13px]">
                <thead>
                  <tr>
                    <Th>Number</Th>
                    <Th className="text-right">Placed</Th>
                    <Th className="text-right">Received</Th>
                    <Th className="text-right">Answered</Th>
                    <Th className="text-right">Talk time out</Th>
                    <Th className="text-right">Talk time in</Th>
                  </tr>
                </thead>
                <tbody>
                  {u.per_subscriber.map((s) => (
                    <tr key={s.number}>
                      <Td className="mono">{s.number}</Td>
                      <Td className="text-right">{s.outgoing.toLocaleString()}</Td>
                      <Td className="text-right">{s.incoming.toLocaleString()}</Td>
                      <Td className="text-right">{s.answered.toLocaleString()}</Td>
                      <Td className="mono text-right">{minutesLabel(s.seconds_out)}</Td>
                      <Td className="mono text-right">{minutesLabel(s.seconds_in)}</Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
          </Card>
        </>
      )}
    </div>
  );
}

function Stat({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="rounded-md border border-line bg-surface-2/40 px-3 py-2">
      <div className="text-[11.5px] text-fg-muted">{label}</div>
      <div className="text-lg font-semibold tabular-nums">{value}</div>
      {sub && <div className="text-[11.5px] text-fg-muted">{sub}</div>}
    </div>
  );
}

/** DayChart is the per-day bar chart: answered calls over the rest. */
function DayChart({ days }: { days: { day: string; calls: number; answered: number; seconds: number }[] }) {
  const max = Math.max(1, ...days.map((d) => d.calls));
  const w = Math.max(days.length * 14, 280);
  const h = 140;
  const bw = w / Math.max(days.length, 1);
  return (
    <div className="overflow-x-auto px-4 py-3">
      <svg width={w} height={h + 22} role="img" aria-label="Calls per day" className="min-w-full">
        {days.map((d, i) => {
          const ch = (d.calls / max) * h;
          const ah = (d.answered / max) * h;
          const x = i * bw + 1;
          return (
            <g key={d.day}>
              <title>{`${d.day}: ${d.calls} calls, ${d.answered} answered, ${minutesLabel(d.seconds)}`}</title>
              <rect x={x} y={h - ch} width={Math.max(bw - 2, 1)} height={ch} className="fill-fg-muted/30" />
              <rect x={x} y={h - ah} width={Math.max(bw - 2, 1)} height={ah} className="fill-accent" />
              {(i === 0 || i === days.length - 1 || i % 7 === 0) && (
                <text x={x} y={h + 14} className="fill-fg-muted text-[10px]">
                  {d.day.slice(5)}
                </text>
              )}
            </g>
          );
        })}
      </svg>
    </div>
  );
}
