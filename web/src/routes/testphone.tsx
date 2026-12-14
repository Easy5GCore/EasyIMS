// Test phone (ADR-0037): two synthetic IMS lines that register through the
// P-CSCF with AKA, call each other, exchange audio through the media proxy
// and hang up, on a schedule, naming the step that failed.
import { Fragment, useEffect, useState } from "react";
import { Link } from "@tanstack/react-router";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ChevronDown, ChevronRight, PhoneCall, Play, Save } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtTime } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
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
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { useTestPhone } from "@/components/testphone/TestPhoneCard";
import {
  ago,
  headline,
  ms,
  settingsError,
  stateLabel,
  stateTone,
  stepTone,
  type TestPhoneRun,
  type TestPhoneSettings,
} from "@/lib/testphone";

export function TestPhonePage() {
  const can = useCan();
  const manage = can("testphone.manage");
  const q = useTestPhone();
  const st = q.data;
  return (
    <Page wide>
      <PageHeader
        icon={<PhoneCall className="size-4.5" />}
        title="Test phone"
        description="Two synthetic IMS lines, A and B, test the whole voice path from the inside: both register through the P-CSCF with IMS-AKA, A calls B, audio flows both ways through the media proxy, A hangs up. A failure names the step."
      />
      <ErrorBox error={q.error} className="mb-4" />
      {q.isPending && (
        <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
          <Spinner /> Loading…
        </Card>
      )}
      {st && (
        <div className="space-y-5">
          <StatusCard manage={manage} />
          <SettingsCard manage={manage} settings={st.settings} />
          <RunsCard />
        </div>
      )}
    </Page>
  );
}

function StatusCard({ manage }: { manage: boolean }) {
  const qc = useQueryClient();
  const q = useTestPhone();
  const st = q.data;
  const run = useMutation({
    mutationFn: () => unwrap(api.POST("/testphone/run")),
    onSuccess: () => {
      toast.success("Test call started");
      void qc.invalidateQueries({ queryKey: ["testphone"] });
    },
    onError: (e) => toast.error(e.message),
  });
  const [poll, setPoll] = useState(false);
  useEffect(() => {
    if (st?.running) setPoll(true);
    if (poll && st && !st.running) {
      setPoll(false);
      void qc.invalidateQueries({ queryKey: ["testphone-runs"] });
    }
  }, [st, poll, qc]);
  useEffect(() => {
    if (!poll) return;
    const t = setInterval(() => void qc.invalidateQueries({ queryKey: ["testphone"] }), 1500);
    return () => clearInterval(t);
  }, [poll, qc]);
  if (!st) return null;
  return (
    <Card>
      <CardHeader
        title="Status"
        actions={
          manage && (
            <Button
              variant="primary"
              size="sm"
              loading={run.isPending || st.running}
              onClick={() => run.mutate()}
              title="Run the test call now, once, without waiting for the schedule"
            >
              <Play className="size-3.5" /> Run now
            </Button>
          )
        }
      />
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
        <Badge tone={stateTone(st.state)}>{stateLabel(st.state)}</Badge>
        <span className="text-[13px]">{st.running ? "A test call is running…" : headline(st)}</span>
        {st.next_run_at && st.settings.enabled && (
          <span className="text-[12px] text-fg-muted">next run at {fmtTime(st.next_run_at)}</span>
        )}
        <span className="text-[12px] text-fg-muted">
          {st.ok_24h} of {st.runs_24h} runs passed in the last 24 hours
        </span>
      </div>
      {st.last && !st.last.ok && (
        <div className="border-t border-line px-4 py-3 text-[13px] text-err">
          {st.last.failed_label}: {st.last.error}
        </div>
      )}
      <div className="overflow-x-auto border-t border-line">
        <Table>
          <thead>
            <tr>
              <Th>Line</Th>
              <Th>Number</Th>
              <Th>Sends from</Th>
              <Th>In the HSS</Th>
            </tr>
          </thead>
          <tbody>
            {st.lines.map((l) => (
              <tr key={l.name}>
                <Td>{l.name}</Td>
                <Td className="tabular-nums">{l.msisdn}</Td>
                <Td className="tabular-nums">{l.source}</Td>
                <Td>{l.provisioned ? <Badge tone="ok">yes</Badge> : <Badge>made by the first run</Badge>}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      </div>
      <p className="border-t border-line px-4 py-2.5 text-[12px] text-fg-muted">
        The lines live in the HSS only, never in the packet core, with keys EasyIMS generates and keeps in its secret
        store; nothing shows or logs them. They are left out of subscriber counts, backups, charging and usage reports.
      </p>
    </Card>
  );
}

function SettingsCard({ manage, settings }: { manage: boolean; settings: TestPhoneSettings }) {
  const qc = useQueryClient();
  const [f, setF] = useState<TestPhoneSettings>(settings);
  const [saved, setSaved] = useState(settings);
  useEffect(() => {
    setF(settings);
    setSaved(settings);
  }, [settings]);
  const err = settingsError(f);
  const dirty = JSON.stringify(f) !== JSON.stringify(saved);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/testphone", { body: f })),
    onSuccess: () => {
      toast.success("Test phone settings saved");
      void qc.invalidateQueries({ queryKey: ["testphone"] });
    },
    onError: (e) => toast.error(e.message),
  });
  const reset = useMutation({
    mutationFn: () => unwrap(api.POST("/testphone/reset-lines")),
    onSuccess: () => {
      toast.success("Test lines deleted; the next run makes new ones");
      void qc.invalidateQueries({ queryKey: ["testphone"] });
    },
    onError: (e) => toast.error(e.message),
  });
  const remove = useMutation({
    mutationFn: () => unwrap(api.DELETE("/testphone/lines")),
    onSuccess: () => {
      toast.success("Test phone switched off and its lines removed");
      void qc.invalidateQueries({ queryKey: ["testphone"] });
    },
    onError: (e) => toast.error(e.message),
  });
  const set = <K extends keyof TestPhoneSettings>(k: K, v: TestPhoneSettings[K]) => setF((x) => ({ ...x, [k]: v }));
  const num = (v: string) => (v === "" ? 0 : Number(v));
  return (
    <Card>
      <CardHeader
        title="Settings"
        description="Off by default. Switching it on makes the two lines in the HSS at the next run."
        actions={
          manage && (
            <Button variant="primary" size="sm" loading={save.isPending} disabled={!dirty || !!err} onClick={() => save.mutate()}>
              <Save className="size-3.5" /> Save
            </Button>
          )
        }
      />
      <div className="grid gap-4 px-4 py-4 md:grid-cols-2 xl:grid-cols-3">
        <Field label="Run the test call on a schedule" hint="Off: it only runs when you press Run now.">
          <div className="flex h-8.5 items-center">
            <Switch checked={f.enabled} disabled={!manage} onCheckedChange={(v) => set("enabled", v)} label="Enabled" />
          </div>
        </Field>
        <Field label="Minutes between runs" hint="1 to 1440. Each run is about 8 seconds of signalling and a few seconds of audio.">
          <Input
            type="number"
            min={1}
            max={1440}
            value={f.interval_minutes}
            disabled={!manage}
            onChange={(e) => set("interval_minutes", num(e.target.value))}
          />
        </Field>
        <Field
          label="Also send an SMS from A to B"
          hint="Through the built-in SMSC (RP-DATA over IMS). Ignored when the site has no built-in SMSC."
        >
          <div className="flex h-8.5 items-center">
            <Switch checked={f.check_sms} disabled={!manage} onCheckedChange={(v) => set("check_sms", v)} label="SMS check" />
          </div>
        </Field>
        <Field
          label="Number of line A"
          hint="Digits only, international format without +. The default is in country code 999, which no operator uses; keep it out of your own numbering. If charging is on and you change it, add it to the charging exempt list."
        >
          <Input value={f.msisdn_a} disabled={!manage} onChange={(e) => set("msisdn_a", e.target.value.trim())} />
        </Field>
        <Field label="Number of line B" hint="Must differ from A.">
          <Input value={f.msisdn_b} disabled={!manage} onChange={(e) => set("msisdn_b", e.target.value.trim())} />
        </Field>
        <Field label="Days of history kept" hint="Runs older than this are deleted.">
          <Input
            type="number"
            min={1}
            max={365}
            value={f.retention_days}
            disabled={!manage}
            onChange={(e) => set("retention_days", num(e.target.value))}
          />
        </Field>
        <Field
          label="Line A sends from"
          hint="The address the P-CSCF sees the phone at. The default is a loopback address on this host, which no real phone can use."
        >
          <Input value={f.source_a} disabled={!manage} onChange={(e) => set("source_a", e.target.value.trim())} />
        </Field>
        <Field label="Line B sends from" hint="Must differ from A.">
          <Input value={f.source_b} disabled={!manage} onChange={(e) => set("source_b", e.target.value.trim())} />
        </Field>
      </div>
      {err && dirty && <p className="px-4 pb-3 text-[12.5px] text-err">{err}</p>}
      {manage && (
        <div className="flex flex-wrap items-center gap-3 border-t border-line px-4 py-3">
          <Button
            variant="outline"
            size="sm"
            loading={reset.isPending}
            onClick={() => {
              if (window.confirm("Delete both test lines and their keys? The next run makes new ones.")) reset.mutate();
            }}
            title="Use this when the HSS and the test phone no longer agree on the keys (for example after restoring the HSS from an old backup)"
          >
            Reset the test lines
          </Button>
          <Button
            variant="outline"
            size="sm"
            loading={remove.isPending}
            onClick={() => {
              if (window.confirm("Switch the test phone off and delete its lines from the HSS?")) remove.mutate();
            }}
          >
            Switch off and remove the lines
          </Button>
        </div>
      )}
    </Card>
  );
}

function RunsCard() {
  const can = useCan();
  const [failedOnly, setFailedOnly] = useState(false);
  const [open, setOpen] = useState<number>();
  const q = useQuery({
    queryKey: ["testphone-runs", failedOnly],
    queryFn: () => unwrap(api.GET("/testphone/runs", { params: { query: { limit: 30, failed: failedOnly } } })),
    placeholderData: keepPreviousData,
    refetchInterval: 20_000,
    enabled: can("testphone.read"),
  });
  const items = q.data?.items ?? [];
  return (
    <Card>
      <CardHeader
        title="Runs"
        description="Newest first, with each step's time. Open a run to see its steps and the SIP messages the two lines sent and received."
        actions={
          <label className="flex items-center gap-2 text-[12.5px] text-fg-muted">
            <Switch checked={failedOnly} onCheckedChange={setFailedOnly} label="Only failed runs" /> Only failed runs
          </label>
        }
      />
      <ErrorBox error={q.error} className="m-4" />
      {q.data && items.length === 0 && <Empty title="No runs yet">Press Run now, or switch the schedule on.</Empty>}
      {items.length > 0 && (
        <div className="overflow-x-auto">
          <Table>
            <thead>
              <tr>
                <Th />
                <Th>Started</Th>
                <Th>Result</Th>
                <Th>Took</Th>
                <Th>Started by</Th>
                <Th>Steps</Th>
              </tr>
            </thead>
            <tbody>
              {items.map((r) => (
                <Fragment key={r.id}>
                  <tr className="cursor-pointer hover:bg-surface-2" onClick={() => setOpen(open === r.id ? undefined : r.id)}>
                    <Td>{open === r.id ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}</Td>
                    <Td className="whitespace-nowrap" title={fmtTime(r.started_at)}>
                      {ago(r.started_at)}
                    </Td>
                    <Td>
                      {r.ok ? <Badge tone="ok">Passed</Badge> : <Badge tone="err">Failed: {r.failed_label}</Badge>}
                    </Td>
                    <Td className="tabular-nums">{ms(r.duration_ms)}</Td>
                    <Td>{r.by}</Td>
                    <Td>
                      <StepDots run={r} />
                    </Td>
                  </tr>
                  {open === r.id && (
                    <tr>
                      <td colSpan={6} className="bg-surface-2 px-4 py-3">
                        <RunDetail id={r.id} />
                      </td>
                    </tr>
                  )}
                </Fragment>
              ))}
            </tbody>
          </Table>
        </div>
      )}
    </Card>
  );
}

function StepDots({ run }: { run: TestPhoneRun }) {
  const tone = { ok: "bg-ok", err: "bg-err", neutral: "bg-line-strong" } as const;
  return (
    <span className="flex gap-1">
      {run.steps.map((s) => (
        <span
          key={s.name}
          className={`size-2.5 rounded-full ${tone[stepTone(s.status)]}`}
          title={`${s.label}: ${s.status}${s.status !== "skipped" ? `, ${ms(s.duration_ms)}` : ""}`}
        />
      ))}
    </span>
  );
}

function RunDetail({ id }: { id: number }) {
  const q = useQuery({
    queryKey: ["testphone-run", id],
    queryFn: () => unwrap(api.GET("/testphone/runs/{id}", { params: { path: { id } } })),
  });
  const [msg, setMsg] = useState<number>();
  if (q.isPending) return <Spinner />;
  if (q.error) return <ErrorBox error={q.error} />;
  const r = q.data;
  const links = r.trace_links ?? {};
  return (
    <div className="space-y-3">
      <Table>
        <thead>
          <tr>
            <Th>Step</Th>
            <Th>Result</Th>
            <Th>Took</Th>
            <Th>Detail</Th>
          </tr>
        </thead>
        <tbody>
          {r.steps.map((s) => (
            <tr key={s.name}>
              <Td>{s.label}</Td>
              <Td>
                <Badge tone={stepTone(s.status)}>{s.status}</Badge>
              </Td>
              <Td className="tabular-nums">{s.status === "skipped" ? "" : ms(s.duration_ms)}</Td>
              <Td className={s.status === "failed" ? "text-err" : "text-fg-muted"}>
                {s.detail}
                {s.call_id && links[s.call_id] ? (
                  <>
                    {" "}
                    <Link to="/trace/$id" params={{ id: String(links[s.call_id]) }} className="text-accent hover:underline">
                      SIP trace
                    </Link>
                  </>
                ) : null}
              </Td>
            </tr>
          ))}
        </tbody>
      </Table>
      <div>
        <p className="label-caps mb-1.5">SIP messages the test lines sent and received</p>
        {r.trace.length === 0 ? (
          <p className="text-[12.5px] text-fg-muted">No message was exchanged: the run stopped before it sent one.</p>
        ) : (
          <ul className="divide-y divide-line rounded-md border border-line bg-surface-1">
            {r.trace.map((m, i) => (
              <li key={i}>
                <button
                  type="button"
                  className="flex w-full items-center gap-3 px-3 py-1.5 text-left text-[12px] hover:bg-surface-2"
                  onClick={() => setMsg(msg === i ? undefined : i)}
                >
                  <span className="w-14 shrink-0 tabular-nums text-fg-subtle">{m.at_ms} ms</span>
                  <Badge tone={m.dir === "send" ? "info" : "neutral"}>
                    {m.line} {m.dir === "send" ? "→ P-CSCF" : "← P-CSCF"}
                  </Badge>
                  <span className="truncate font-mono">{m.summary}</span>
                </button>
                {msg === i && (
                  <pre className="overflow-x-auto bg-surface-2 px-4 py-2 font-mono text-[11.5px] leading-relaxed">{m.text}</pre>
                )}
              </li>
            ))}
          </ul>
        )}
        <Callout tone="info" title="What the messages show" className="mt-3">
          They are what the two test lines themselves sent and received, so they exist for every run, whether or not the SIP
          trace was capturing. Digest responses and resynchronisation tokens are masked. Where the SIP trace also holds the
          dialog, a link opens it.
        </Callout>
      </div>
    </div>
  );
}
