// Test phone (ADR-0037): two synthetic IMS lines that register through the
// P-CSCF with AKA, call each other, exchange audio through the media proxy
// and hang up, on a schedule, naming the step that failed; and, on demand,
// call a real phone from either line and measure the audio both ways.
import { Fragment, useEffect, useState } from "react";
import { useSearch } from "@tanstack/react-router";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  Activity,
  ChevronDown,
  ChevronRight,
  ListChecks,
  PhoneCall,
  PhoneOff,
  PhoneForwarded,
  PhoneOutgoing,
  Play,
  Save,
  SlidersHorizontal,
  Undo2,
} from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtTime } from "@/lib/utils";
import { socket } from "@/lib/ws";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  Dot,
  Empty,
  ErrorBox,
  Field,
  Input,
  PageActionBar,
  PageHeader,
  Segmented,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { SubscriberPicker } from "@/components/pstn/dids";
import { useTestPhone } from "@/components/testphone/TestPhoneCard";
import { ServicesTab } from "@/components/testphone/ServicesTab";
import {
  CallEvents,
  CallFacts,
  MediaTable,
  SipMessageList,
  SipMessagesNote,
  StepTable,
} from "@/components/testphone/CallDetail";
import {
  ago,
  callLimits,
  callRequestError,
  callStateLabel,
  callStateTone,
  headline,
  ms,
  runKindLabel,
  settingsError,
  stateLabel,
  stateTone,
  stepTone,
  type TestPhoneCall,
  type TestPhoneCallRequest,
  type TestPhoneRun,
  type TestPhoneSettings,
} from "@/lib/testphone";
import { useLiveQuery } from "@/lib/live";

const tabs = [
  { key: "status", title: "Status", icon: Activity },
  { key: "call", title: "Call a phone", icon: PhoneOutgoing },
  { key: "services", title: "Supplementary services", icon: PhoneForwarded },
  { key: "runs", title: "Runs", icon: ListChecks },
  { key: "settings", title: "Settings", icon: SlidersHorizontal },
] as const;
type TabKey = (typeof tabs)[number]["key"];

/** validateTestPhoneSearch: /testphone?tab=call (or runs, settings) opens a tab. */
export function validateTestPhoneSearch(s: Record<string, unknown>): { tab?: string } {
  return typeof s.tab === "string" ? { tab: s.tab } : {};
}

export function TestPhonePage() {
  const can = useCan();
  const manage = can("testphone.manage");
  const qc = useQueryClient();
  const q = useTestPhone();
  const st = q.data;
  const search = useSearch({ strict: false }) as { tab?: string };
  const [tab, setTab] = useState<TabKey>(tabs.find((t) => t.key === search.tab)?.key ?? "status");
  const [openRun, setOpenRun] = useState<number>();

  // Live updates: the server publishes on the "testphone" topic whenever a
  // call changes or a run is stored.
  useEffect(
    () =>
      socket.subscribe("testphone", () => {
        void qc.invalidateQueries({ queryKey: ["testphone-call"] });
        void qc.invalidateQueries({ queryKey: ["testphone-services"] });
        void qc.invalidateQueries({ queryKey: ["testphone"] });
      }),
    [qc],
  );

  // The settings form lives here so that switching tabs keeps unsaved edits.
  const [f, setF] = useState<TestPhoneSettings>();
  const [saved, setSaved] = useState<TestPhoneSettings>();
  const settings = st?.settings;
  useEffect(() => {
    if (!settings) return;
    setF(settings);
    setSaved(settings);
  }, [settings]);
  const dirty = !!f && JSON.stringify(f) !== JSON.stringify(saved);
  const err = f ? settingsError(f) : "";
  const save = useMutation({
    mutationFn: (body: TestPhoneSettings) => unwrap(api.PUT("/testphone", { body })),
    onSuccess: () => {
      toast.success("Test phone settings saved");
      void qc.invalidateQueries({ queryKey: ["testphone"] });
    },
    onError: (e) => toast.error(e.message),
  });

  return (
    <Page wide>
      <PageHeader
        icon={<PhoneCall className="size-4.5" />}
        title="Test phone"
        description="Two synthetic IMS lines, A and B, test the whole voice path from the inside: both register through the P-CSCF with IMS-AKA, A calls B, audio flows both ways through the media proxy, A hangs up. A failure names the step. Either line can also call a real phone on demand, to check a subscriber's calls and audio, and the Supplementary services tab shows a subscriber's forwarding settings and proves the network applies them."
      />
      <ErrorBox error={q.error} className="mb-4" />
      {q.isPending && (
        <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
          <Spinner /> Loading…
        </Card>
      )}
      {st && f && (
        <>
          <div className="mb-4 flex justify-center">
            <Segmented<TabKey>
              value={tab}
              onChange={setTab}
              options={tabs.map((t) => {
                const Icon = t.icon;
                return {
                  value: t.key,
                  label: (
                    <>
                      <Icon className="size-3.5" /> {t.title}
                      {t.key === "call" && st.call_active && <Dot tone="accent" pulse />}
                    </>
                  ),
                };
              })}
            />
          </div>
          {tab === "status" && <StatusCard manage={manage} />}
          {tab === "call" && (
            <CallTab
              manage={manage}
              testLines={st.lines.map((l) => l.msisdn)}
              busy={st.running}
              openRun={(id) => {
                setOpenRun(id);
                setTab("runs");
              }}
            />
          )}
          {tab === "services" && (
            <ServicesTab
              manage={manage}
              testLines={st.lines.map((l) => l.msisdn)}
              busy={st.running}
              openRun={(id) => {
                setOpenRun(id);
                setTab("runs");
              }}
            />
          )}
          {tab === "runs" && <RunsCard open={openRun} setOpen={setOpenRun} />}
          {tab === "settings" && (
            <SettingsCard manage={manage} f={f} setF={setF} err={dirty ? err : ""} />
          )}
          {tab === "settings" && manage && (
            <PageActionBar>
              {st.settings.enabled ? <Badge tone="ok">schedule on</Badge> : <Badge>schedule off</Badge>}
              {dirty && (
                <Badge tone="warn">
                  <Dot tone="warn" /> unsaved changes
                </Badge>
              )}
              {dirty && (
                <Button variant="ghost" size="sm" onClick={() => setF(saved)} disabled={save.isPending}>
                  <Undo2 className="size-3.5" /> Discard
                </Button>
              )}
              <Button
                variant="primary"
                size="sm"
                disabled={!dirty || !!err}
                loading={save.isPending}
                onClick={() => save.mutate(f)}
                title="Saved settings apply at once: the test phone has nothing to deploy"
              >
                <Save className="size-3.5" /> Save
              </Button>
            </PageActionBar>
          )}
        </>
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
        description="Of the scheduled test between lines A and B. Calls to phones are kept in the runs but never change this state."
        actions={
          manage && (
            <Button
              variant="primary"
              size="sm"
              loading={run.isPending || st.running}
              disabled={st.call_active}
              onClick={() => run.mutate()}
              title={
                st.call_active
                  ? "A line is calling a phone: the test runs once that call ends"
                  : "Run the test call now, once, without waiting for the schedule"
              }
            >
              <Play className="size-3.5" /> Run now
            </Button>
          )
        }
      />
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
        <Badge tone={stateTone(st.state)}>{stateLabel(st.state)}</Badge>
        <span className="text-[13px]">{st.running ? "A test call is running…" : headline(st)}</span>
        {st.call_active && <Badge tone="accent">calling a phone</Badge>}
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

/* ---------- Call a phone ---------- */

function useCurrentCall() {
  const can = useCan();
  const qc = useQueryClient();
  const q = useLiveQuery({
    topic: "status:testphone-call",
    queryKey: ["testphone-call"],
    queryFn: () => unwrap(api.GET("/testphone/calls/current")),
    enabled: can("testphone.read"),
    // The websocket says when to refetch; while a call is up the counters
    // also move every second, so poll then.
    refetchInterval: 1000,
  });
  const active = !!q.data?.call?.active;
  const [was, setWas] = useState(false);
  useEffect(() => {
    if (was && !active) {
      void qc.invalidateQueries({ queryKey: ["testphone-runs"] });
      void qc.invalidateQueries({ queryKey: ["testphone"] });
    }
    setWas(active);
  }, [active, was, qc]);
  return q;
}

function CallTab({
  manage,
  testLines,
  busy,
  openRun,
}: {
  manage: boolean;
  testLines: string[];
  busy: boolean;
  openRun: (id: number) => void;
}) {
  const qc = useQueryClient();
  const q = useCurrentCall();
  const call = q.data?.call;
  const [line, setLine] = useState<"A" | "B">("A");
  const [mode, setMode] = useState<"subscriber" | "number">("subscriber");
  const [msisdn, setMsisdn] = useState("");
  const [number, setNumber] = useState("");
  const [duration, setDuration] = useState(callLimits.durationDefault);
  const [ring, setRing] = useState(callLimits.ringDefault);
  const req: TestPhoneCallRequest = {
    line,
    target: mode === "subscriber" ? msisdn : number.trim(),
    duration_s: duration,
    ring_s: ring,
  };
  const [touched, setTouched] = useState(false);
  const err = callRequestError(req, testLines);
  const place = useMutation({
    mutationFn: (body: TestPhoneCallRequest) => unwrap(api.POST("/testphone/calls", { body })),
    onSuccess: (r) => {
      qc.setQueryData(["testphone-call"], r);
      void qc.invalidateQueries({ queryKey: ["testphone"] });
    },
    onError: (e) => toast.error(e.message),
  });
  const hangup = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/testphone/calls/{id}/hangup", { params: { path: { id } } })),
    onSuccess: (r) => qc.setQueryData(["testphone-call"], r),
    onError: (e) => toast.error(e.message),
  });
  const active = !!call?.active;
  const num = (v: string) => (v === "" ? 0 : Number(v));
  return (
    <div className="space-y-5">
      {manage && (
        <Card>
          <CardHeader
            title="Call a phone"
            description="A test line registers, calls the phone, plays a tone to it when it answers, measures the audio both ways and hangs up. Emergency numbers are refused."
          />
          <fieldset disabled={active || place.isPending} className="grid min-w-0 gap-4 px-4 py-4 md:grid-cols-2 xl:grid-cols-4">
            <Field label="Who to call" hint={mode === "subscriber" ? "A subscriber in the HSS, by number, IMSI, ICCID or IMPU." : "A number as a phone would dial it, or a sip: or tel: URI."}>
              <div className="flex flex-col gap-2">
                <Segmented<"subscriber" | "number">
                  value={mode}
                  onChange={setMode}
                  options={[
                    { value: "subscriber", label: "Subscriber" },
                    { value: "number", label: "Number or URI" },
                  ]}
                />
                {mode === "subscriber" ? (
                  <SubscriberPicker value={msisdn} onChange={setMsisdn} invalid={touched && !!err} showRegistered />
                ) : (
                  <Input
                    className="mono"
                    value={number}
                    placeholder="15550001234 or sip:…"
                    aria-label="Number or URI to call"
                    aria-invalid={(touched && !!err) || undefined}
                    onChange={(e) => setNumber(e.target.value)}
                  />
                )}
              </div>
            </Field>
            <Field label="Calling line" hint="The test line that places the call; its number is the caller ID the phone shows.">
              <Select value={line} onChange={(e) => setLine(e.target.value as "A" | "B")}>
                <option value="A">Line A ({testLines[0]})</option>
                <option value="B">Line B ({testLines[1]})</option>
              </Select>
            </Field>
            <Field
              label="Seconds connected"
              hint={`${callLimits.durationMin} to ${callLimits.durationMax}. The line hangs up after this; Hang up ends it sooner.`}
            >
              <Input
                type="number"
                min={callLimits.durationMin}
                max={callLimits.durationMax}
                value={duration}
                onChange={(e) => setDuration(num(e.target.value))}
              />
            </Field>
            <Field
              label="Seconds to wait for the answer"
              hint={`${callLimits.ringMin} to ${callLimits.ringMax}. Unanswered by then, the line cancels the call.`}
            >
              <Input
                type="number"
                min={callLimits.ringMin}
                max={callLimits.ringMax}
                value={ring}
                onChange={(e) => setRing(num(e.target.value))}
              />
            </Field>
          </fieldset>
          <div className="flex flex-wrap items-center gap-3 border-t border-line px-4 py-3">
            <Button
              variant="primary"
              size="sm"
              loading={place.isPending}
              disabled={active || busy || (touched && !!err)}
              title={busy ? "The scheduled test is running: call once it ends" : undefined}
              onClick={() => {
                setTouched(true);
                if (!err) place.mutate(req);
              }}
            >
              <PhoneOutgoing className="size-3.5" /> Call
            </Button>
            {active && call && (
              <Button variant="danger" size="sm" loading={hangup.isPending} onClick={() => hangup.mutate(call.id)}>
                <PhoneOff className="size-3.5" /> Hang up
              </Button>
            )}
            {touched && err && <span className="text-[12.5px] text-err">{err}</span>}
          </div>
        </Card>
      )}
      <ErrorBox error={q.error} />
      {call ? (
        <LiveCall call={call} openRun={openRun} />
      ) : (
        q.data && (
          <Card>
            <Empty title="No call yet">
              {manage
                ? "Pick who to call and press Call. The call's progress shows here as it happens."
                : "Calls to phones need the testphone.manage permission; their progress shows here."}
            </Empty>
          </Card>
        )
      )}
    </div>
  );
}

function LiveCall({ call, openRun }: { call: TestPhoneCall; openRun: (id: number) => void }) {
  const [showTrace, setShowTrace] = useState(false);
  return (
    <Card>
      <CardHeader
        title={call.active ? "Call in progress" : "Last call"}
        description={`Placed by ${call.by} at ${fmtTime(call.started_at)}`}
        actions={
          <div className="flex items-center gap-2">
            <Badge tone={callStateTone(call)}>
              {call.active && <Dot tone={callStateTone(call)} pulse />}
              {callStateLabel(call)}
            </Badge>
            {call.run_id != null && (
              <Button variant="outline" size="sm" onClick={() => openRun(call.run_id!)}>
                Open in Runs
              </Button>
            )}
          </div>
        }
      />
      <div className="space-y-5 px-4 py-4">
        {!call.active && !call.ok && call.error && (
          <p className="text-[13px] text-err">
            {call.steps.find((s) => s.name === call.failed_step)?.label ?? "Failed"}: {call.error}
          </p>
        )}
        <CallFacts call={call} />
        <div>
          <p className="label-caps mb-1.5">Audio</p>
          <MediaTable call={call} />
        </div>
        <div className="grid gap-5 xl:grid-cols-2">
          <div>
            <p className="label-caps mb-1.5">Progress</p>
            <CallEvents call={call} />
          </div>
          <div>
            <p className="label-caps mb-1.5">Steps</p>
            <StepTable steps={call.steps} />
          </div>
        </div>
        <div>
          <button
            type="button"
            className="label-caps mb-1.5 flex items-center gap-1 hover:text-fg"
            onClick={() => setShowTrace(!showTrace)}
          >
            {showTrace ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />} SIP messages the
            test line sent and received
          </button>
          {showTrace && <SipMessageList trace={call.trace ?? []} hidden={call.target_hidden} />}
        </div>
      </div>
    </Card>
  );
}

/* ---------- Settings ---------- */

function SettingsCard({
  manage,
  f,
  setF,
  err,
}: {
  manage: boolean;
  f: TestPhoneSettings;
  setF: React.Dispatch<React.SetStateAction<TestPhoneSettings | undefined>>;
  err: string;
}) {
  const qc = useQueryClient();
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
  const set = <K extends keyof TestPhoneSettings>(k: K, v: TestPhoneSettings[K]) =>
    setF((x) => (x ? { ...x, [k]: v } : x));
  const num = (v: string) => (v === "" ? 0 : Number(v));
  return (
    <Card>
      <CardHeader
        title="Settings"
        description="Off by default. Switching it on makes the two lines in the HSS at the next run. Calls to phones use the same lines and need no schedule."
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
        <Field label="Days of history kept" hint="Runs older than this are deleted, calls to phones included.">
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
          hint="The address the P-CSCF sees the phone at, for signalling and audio. The default is a loopback address on this host, which no real phone can use."
        >
          <Input value={f.source_a} disabled={!manage} onChange={(e) => set("source_a", e.target.value.trim())} />
        </Field>
        <Field label="Line B sends from" hint="Must differ from A.">
          <Input value={f.source_b} disabled={!manage} onChange={(e) => set("source_b", e.target.value.trim())} />
        </Field>
      </div>
      {err && <p className="px-4 pb-3 text-[12.5px] text-err">{err}</p>}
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

/* ---------- Runs ---------- */

type KindFilter = "all" | "self_test" | "call" | "services";

function RunsCard({ open, setOpen }: { open?: number; setOpen: (id?: number) => void }) {
  const can = useCan();
  const [failedOnly, setFailedOnly] = useState(false);
  const [kind, setKind] = useState<KindFilter>("all");
  const q = useQuery({
    queryKey: ["testphone-runs", failedOnly, kind],
    queryFn: () =>
      unwrap(
        api.GET("/testphone/runs", {
          params: { query: { limit: 30, failed: failedOnly, kind: kind === "all" ? undefined : kind } },
        }),
      ),
    placeholderData: keepPreviousData,
    refetchInterval: 20_000,
    enabled: can("testphone.read"),
  });
  const items = q.data?.items ?? [];
  return (
    <Card>
      <CardHeader
        title="Runs"
        description="Newest first: the scheduled tests between the lines and the calls to phones, with each step's time. Open a run to see its steps, the call's audio and the SIP messages the lines sent and received."
        actions={
          <div className="flex flex-wrap items-center gap-3">
            <Segmented<KindFilter>
              value={kind}
              onChange={setKind}
              options={[
                { value: "all", label: "All" },
                { value: "self_test", label: "Self-tests" },
                { value: "call", label: "Calls to phones" },
                { value: "services", label: "Services tests" },
              ]}
            />
            <label className="flex items-center gap-2 text-[12.5px] text-fg-muted">
              <Switch checked={failedOnly} onCheckedChange={setFailedOnly} label="Only failed runs" /> Only failed runs
            </label>
          </div>
        }
      />
      <ErrorBox error={q.error} className="m-4" />
      {q.data && items.length === 0 && <Empty title="No runs yet">Press Run now, switch the schedule on, or call a phone.</Empty>}
      {items.length > 0 && (
        <div className="overflow-x-auto">
          <Table>
            <thead>
              <tr>
                <Th />
                <Th>Started</Th>
                <Th>What</Th>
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
                    <Td className={r.kind !== "self_test" ? "mono text-[12.5px]" : "text-fg-muted"}>{runKindLabel(r)}</Td>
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
                      <td colSpan={7} className="bg-surface-2 px-4 py-3">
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
  if (q.isPending) return <Spinner />;
  if (q.error) return <ErrorBox error={q.error} />;
  const r = q.data;
  return (
    <div className="space-y-4">
      {r.call && (
        <div className="space-y-4 rounded-md border border-line bg-surface-1 p-3">
          <CallFacts call={r.call} />
          <MediaTable call={r.call} />
          {r.call.events.length > 0 && (
            <details>
              <summary className="label-caps cursor-pointer">Progress</summary>
              <div className="mt-1.5">
                <CallEvents call={r.call} />
              </div>
            </details>
          )}
        </div>
      )}
      <StepTable steps={r.steps} links={r.trace_links ?? {}} />
      <div>
        <p className="label-caps mb-1.5">SIP messages the test lines sent and received</p>
        <SipMessageList trace={r.trace} hidden={r.trace_hidden} />
        <SipMessagesNote />
      </div>
    </div>
  );
}
