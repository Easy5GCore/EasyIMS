// The Charging page's "Charged calls" tab (ADR-0031, amendment "Charging
// records"): the calls and SMS the IMS charged or tried to charge, in
// either mode, filtered and paged, with a CSV export, what each field and
// result means, and how long records are kept. Logic in lib/chargingrecords.
import { Fragment, useEffect, useState } from "react";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Download,
  Info,
  MessageSquare,
  Phone,
  RefreshCw,
  Save,
  X,
} from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import {
  DIRECTIONS,
  durationLabel,
  emptyFilter,
  exportHref,
  FIELDS,
  fieldText,
  filterError,
  MAX_RECORDS,
  PAGE_SIZE,
  POLICIES,
  rcLabel,
  recordQuery,
  RESULTS,
  RETENTION_DAYS,
  retentionError,
  usageLabel,
  type ChargingRecord,
  type ChargingRecordCollector,
  type ChargingRecordSettings,
  type RecordFilter,
} from "@/lib/chargingrecords";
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
  Select,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";

export function RecordsTab() {
  const can = useCan();
  if (!can("logs.read")) {
    return (
      <Callout tone="info" title="Charged calls need the logs permission">
        Charging records name subscribers and whom they called, like the SIP
        trace: reading them needs a role with logs.read.
      </Callout>
    );
  }
  return <Records admin={can("system.write")} />;
}

function Records({ admin }: { admin: boolean }) {
  const qc = useQueryClient();
  const [form, setForm] = useState<RecordFilter>(emptyFilter);
  const [filter, setFilter] = useState<RecordFilter>(emptyFilter);
  const [offset, setOffset] = useState(0);
  const [open, setOpen] = useState<number>();
  const formErr = filterError(form);

  const q = useQuery({
    queryKey: ["charging-records", filter, offset],
    queryFn: () =>
      unwrap(
        api.GET("/charging/records", {
          params: { query: { ...recordQuery(filter), offset, limit: PAGE_SIZE } },
        }),
      ),
    placeholderData: keepPreviousData,
    refetchInterval: 30_000,
  });
  const collect = useMutation({
    mutationFn: () => unwrap(api.POST("/charging/records/collect")),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["charging-records"] }),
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
  const set = <K extends keyof RecordFilter>(k: K, v: RecordFilter[K]) =>
    setForm((f) => ({ ...f, [k]: v }));

  const page = q.data;
  const total = page?.total ?? 0;
  const filtered = JSON.stringify(filter) !== JSON.stringify(emptyFilter());

  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Charged calls and SMS"
          description="Every call leg the S-CSCF charged or tried to charge, and every SMS the built-in SMSC charged, in OCS and in CHF mode, newest first. Collected from the S-CSCF, the SMSC and the CHF gateway every 15 seconds; a CHF-mode call's parts are merged by its Ro Session-Id."
          actions={
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                loading={collect.isPending}
                onClick={() => collect.mutate()}
                title="Collect the records now, instead of within 15 seconds"
              >
                <RefreshCw className="size-3.5" /> Collect now
              </Button>
              <a
                href={exportHref(filter)}
                download
                className="inline-flex h-7 items-center gap-1.5 rounded-md border border-line bg-transparent px-2.5 text-xs font-medium text-fg hover:bg-surface-3"
                title="Download the records matching the filter as CSV (at most 100,000, newest first)"
              >
                <Download className="size-3.5" /> Export CSV
              </a>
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
            <Field label="Subscriber or other party" hint="Part of a number, IMSI or URI">
              <Input
                value={form.subscriber}
                maxLength={64}
                placeholder="e.g. 3342012860"
                onChange={(e) => set("subscriber", e.target.value)}
              />
            </Field>
          </div>
          <Field label="From">
            <Input type="date" value={form.from} onChange={(e) => set("from", e.target.value)} />
          </Field>
          <Field label="To (inclusive)">
            <Input type="date" value={form.to} onChange={(e) => set("to", e.target.value)} />
          </Field>
          <Field label="Kind">
            <Select value={form.kind} onChange={(e) => set("kind", e.target.value as RecordFilter["kind"])}>
              <option value="">Calls and SMS</option>
              <option value="call">Calls</option>
              <option value="sms">SMS</option>
            </Select>
          </Field>
          <Field label="Mode">
            <Select value={form.mode} onChange={(e) => set("mode", e.target.value as RecordFilter["mode"])}>
              <option value="">Both</option>
              <option value="ocs">OCS (Ro)</option>
              <option value="chf">CHF (Nchf)</option>
            </Select>
          </Field>
          <div className="col-span-2 md:col-span-1 xl:col-span-2">
            <Field label="Result">
              <Select value={form.result} onChange={(e) => set("result", e.target.value as RecordFilter["result"])}>
                <option value="">Any result</option>
                {Object.entries(RESULTS).map(([k, r]) => (
                  <option key={k} value={k}>
                    {r.label}
                  </option>
                ))}
              </Select>
            </Field>
          </div>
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
          <Empty title={filtered ? "No record matches the filter" : "No charged calls or SMS yet"}>
            {filtered
              ? "Change or clear the filter."
              : "Records appear here once charging is on and deployed, and a subscriber makes a call or sends an SMS."}
          </Empty>
        ) : (
          <>
            <Table className="text-[13px]">
              <thead>
                <tr>
                  <Th className="w-6" />
                  <Th title={fieldText("started_at")}>Started</Th>
                  <Th title={fieldText("subscriber")}>Subscriber</Th>
                  <Th title={fieldText("other_party")}>Other party</Th>
                  <Th className="text-right" title={fieldText("used")}>Used</Th>
                  <Th title={fieldText("result")}>Result</Th>
                  <Th title={fieldText("mode")}>Mode</Th>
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
                      <Td className="whitespace-nowrap">
                        <span className="inline-flex items-center gap-1.5">
                          {r.kind === "sms" ? (
                            <MessageSquare className="size-3.5 text-fg-muted" aria-label="SMS" />
                          ) : (
                            <Phone className="size-3.5 text-fg-muted" aria-label="Call" />
                          )}
                          {fmtTime(r.started_at)}
                        </span>
                      </Td>
                      <Td className="mono max-w-[14rem] truncate" title={r.subscriber}>
                        {r.subscriber || "—"}
                      </Td>
                      <Td className="mono max-w-[14rem] truncate" title={r.other_party}>
                        {r.other_party || "—"}
                      </Td>
                      <Td className="mono text-right whitespace-nowrap">{usageLabel(r)}</Td>
                      <Td>
                        <ResultBadge r={r} />
                      </Td>
                      <Td className="uppercase text-fg-muted">{r.mode || "—"}</Td>
                    </tr>
                    {open === r.id && (
                      <tr>
                        <td colSpan={7} className="border-b border-line bg-surface-2/40 px-4 py-3">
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

function ResultBadge({ r }: { r: ChargingRecord }) {
  const info = RESULTS[r.result];
  return (
    <Badge tone={info?.tone ?? "neutral"} title={info?.text}>
      {info?.label ?? r.result}
    </Badge>
  );
}

/** RecordDetail shows every field of one record. */
function RecordDetail({ r }: { r: ChargingRecord }) {
  const units = r.units === "messages" ? "SMS" : "s";
  const rows: [string, React.ReactNode][] = [
    ["kind", r.kind === "sms" ? "SMS" : "Call"],
    ["direction", DIRECTIONS[r.direction] ?? r.direction],
    ["subscriber", <span className="mono">{r.subscriber || "—"}</span>],
    ["other_party", <span className="mono">{r.other_party || "—"}</span>],
    ["started_at", fmtTime(r.started_at)],
    ["answered_at", fmtTime(r.answered_at)],
    ["ended_at", fmtTime(r.ended_at)],
    ["duration_s", durationLabel(r.duration_s)],
    ["requested", `${r.requested.toLocaleString()} ${units}`],
    ["granted", `${r.granted.toLocaleString()} ${units}`],
    ["used", `${r.used.toLocaleString()} ${units}`],
    ["result", <ResultBadge r={r} />],
    ["policy", r.policy ? POLICIES[r.policy] ?? r.policy : "—"],
    ["rc_initial", rcLabel(r.rc_initial)],
    ["rc_update", rcLabel(r.rc_update)],
    ["rc_final", rcLabel(r.rc_final)],
    ["ccrs", r.ccrs],
    ["mode", r.mode === "chf" ? "CHF (through easyims-chfgw)" : r.mode === "ocs" ? "OCS (Ro)" : "—"],
    ["peer", <span className="mono">{r.peer || "—"}</span>],
    ["chf", <span className="mono">{r.chf || "—"}</span>],
    ["resource", <span className="mono">{r.resource || "—"}</span>],
    ["session_id", <span className="mono">{r.session_id || "—"}</span>],
    ["call_id", <span className="mono">{r.call_id || "—"}</span>],
    ["sources", r.sources.join(", ") || "—"],
    ["id", r.id],
  ];
  return (
    <div className="space-y-2">
      {r.reason && (
        <p className="text-[13px]">
          <span className="text-fg-muted">Reason: </span>
          {r.reason}
        </p>
      )}
      <dl className="grid grid-cols-1 gap-x-6 gap-y-1.5 text-[12.5px] sm:grid-cols-2 lg:grid-cols-3">
        {rows.map(([k, v]) => (
          <div key={k} className="min-w-0" title={fieldText(k)}>
            <dt className="text-[11.5px] text-fg-muted">{FIELDS.find((f) => f.key === k)?.label ?? k}</dt>
            <dd className="break-all">{v}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

/** Retention: how long records are kept, and the collector's state. */
function Retention({
  settings,
  collector,
  admin,
}: {
  settings: ChargingRecordSettings;
  collector: ChargingRecordCollector;
  admin: boolean;
}) {
  const qc = useQueryClient();
  const [days, setDays] = useState(String(settings.retention_days));
  const [max, setMax] = useState(String(settings.max_records));
  useEffect(() => {
    setDays(String(settings.retention_days));
    setMax(String(settings.max_records));
  }, [settings.retention_days, settings.max_records]);
  const next = { retention_days: Number(days), max_records: Number(max) };
  const err = retentionError(next);
  const dirty = next.retention_days !== settings.retention_days || next.max_records !== settings.max_records;
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/charging/records/settings", { body: next })),
    onSuccess: () => {
      toast.success("Saved. Older records are removed in the background.");
      void qc.invalidateQueries({ queryKey: ["charging-records"] });
    },
  });
  return (
    <Card>
      <CardHeader
        title="Retention"
        description="Records older than this, or beyond the most recent so many, are removed (checked every hour and on save). The CSV export is the way to keep them longer."
        actions={<HistoryButton kind="chargingrecords" label="Retention history" />}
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
        <Field label="Keep at most (records)" hint={`${MAX_RECORDS.min.toLocaleString()} to ${MAX_RECORDS.max.toLocaleString()}; default ${MAX_RECORDS.def.toLocaleString()}`}>
          <Input
            type="number"
            min={MAX_RECORDS.min}
            max={MAX_RECORDS.max}
            value={max}
            disabled={!admin}
            onChange={(e) => setMax(e.target.value)}
          />
        </Field>
        <div className="flex items-start pt-5.5">
          {admin ? (
            <Button
              variant="primary"
              size="sm"
              disabled={!dirty || !!err}
              loading={save.isPending}
              onClick={() => save.mutate()}
            >
              <Save className="size-3.5" /> Save retention
            </Button>
          ) : (
            <Badge>needs system.write to change</Badge>
          )}
        </div>
        <dl className="text-[12.5px]">
          <dt className="text-[11.5px] text-fg-muted">Collector</dt>
          <dd>
            {collector.last_run ? `last ran ${fmtRelative(collector.last_run)}` : "not run yet"}
            {": "}
            {collector.stored.toLocaleString()} stored
            {collector.bad > 0 && <span className="text-warn">, {collector.bad.toLocaleString()} unreadable lines skipped</span>}
            {collector.errors.length > 0 && (
              <span className="text-warn">
                ; could not collect from {collector.errors.join(", ")} (see the API log)
              </span>
            )}
          </dd>
        </dl>
      </div>
      {err && dirty && <p className="px-4 pb-3 text-xs text-err">{err}</p>}
      <ErrorBox error={save.error} className="mx-4 mb-3" />
    </Card>
  );
}

/** FieldGuide explains each field and result (and so each CSV column). */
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
            <p className="label-caps mt-4 mb-2">Failure policies</p>
            <dl className="space-y-1.5">
              {Object.entries(POLICIES).map(([k, t]) => (
                <div key={k}>
                  <dt className="mono text-[11.5px] text-fg-muted">{k}</dt>
                  <dd className="text-fg-muted">{t}</dd>
                </div>
              ))}
            </dl>
          </div>
        </div>
      )}
    </Card>
  );
}
