// Test phone, "Supplementary services": what a subscriber's forwarding is
// (read only: what XCAP holds and whether it is in force) and a test that
// sets forward-all to a test line, calls the subscriber through the network,
// looks for the diversion in the SIP messages and puts the settings back.
import { useEffect, useState } from "react";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Eye, FlaskConical, RotateCcw, Square } from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtTime } from "@/lib/utils";
import { Badge, Button, Callout, Card, CardHeader, Dot, Empty, ErrorBox, Field, Input, Spinner, Table, Td, Th } from "@/components/ui";
import { SubscriberPicker } from "@/components/pstn/dids";
import { StepTable } from "@/components/testphone/CallDetail";
import {
  ago,
  changedByText,
  evidenceRows,
  forwardLabel,
  forwardTone,
  phoneHasUsedUt,
  restoreText,
  servicesLimits,
  servicesProgress,
  servicesRequestError,
  servicesStateLabel,
  servicesStateTone,
  type ForwardingView,
  type ServicesTestState,
} from "@/lib/testphone";

/** useResolvedImsi finds the IMSI of the subscriber with a number picked in the list. */
function useResolvedImsi(msisdn: string) {
  const can = useCan();
  const q = useQuery({
    queryKey: ["subscribers", "resolve", msisdn],
    queryFn: () => unwrap(api.GET("/subscribers", { params: { query: { q: msisdn, limit: 10 } } })),
    enabled: !!msisdn && can("subscribers.read"),
    placeholderData: keepPreviousData,
  });
  const hit = q.data?.items.find((s) => s.msisdn === msisdn || (s.extra_msisdns ?? []).includes(msisdn));
  return { imsi: hit?.imsi ?? "", loading: q.isFetching, notFound: !!msisdn && !!q.data && !hit };
}

export function useServicesTest() {
  const can = useCan();
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["testphone-services"],
    queryFn: () => unwrap(api.GET("/testphone/services-test")),
    enabled: can("testphone.read") && can("subscribers.read"),
    refetchInterval: (query) => (query.state.data?.test?.active ? 1500 : false),
  });
  const active = !!q.data?.test?.active;
  const [was, setWas] = useState(false);
  useEffect(() => {
    if (was && !active) void qc.invalidateQueries({ queryKey: ["testphone-runs"] });
    setWas(active);
  }, [active, was, qc]);
  return q;
}

export function ServicesTab({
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
  const can = useCan();
  const qc = useQueryClient();
  const canRead = can("subscribers.read");
  const canRun = manage && can("subscribers.write");
  const [msisdn, setMsisdn] = useState("");
  const [ring, setRing] = useState(servicesLimits.ringDefault);
  const [touched, setTouched] = useState(false);
  const { imsi, loading, notFound } = useResolvedImsi(msisdn);
  const err = servicesRequestError(imsi, ring, testLines, msisdn);
  const [viewImsi, setViewImsi] = useState("");
  const status = useServicesTest();
  const test = status.data?.test;
  const active = !!test?.active;

  const view = useQuery({
    queryKey: ["testphone-forwarding", viewImsi],
    queryFn: () => unwrap(api.GET("/testphone/forwarding/{imsi}", { params: { path: { imsi: viewImsi } } })),
    enabled: !!viewImsi && canRead,
    retry: false,
  });
  const start = useMutation({
    mutationFn: () => unwrap(api.POST("/testphone/services-test", { body: { imsi, ring_s: ring } })),
    onSuccess: (r) => {
      qc.setQueryData(["testphone-services"], r);
      void qc.invalidateQueries({ queryKey: ["testphone"] });
    },
    onError: (e) => toast.error(e.message),
  });
  const cancel = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/testphone/services-test/{id}/cancel", { params: { path: { id } } })),
    onSuccess: (r) => qc.setQueryData(["testphone-services"], r),
    onError: (e) => toast.error(e.message),
  });
  const restore = useMutation({
    mutationFn: () => unwrap(api.POST("/testphone/services-test/restore")),
    onSuccess: (r) => {
      qc.setQueryData(["testphone-services"], r);
      toast.success(r.pending_restore ? "The settings are still not restored" : "The subscriber's settings are restored");
    },
    onError: (e) => toast.error(e.message),
  });

  if (!canRead)
    return (
      <Card>
        <Empty title="Needs the subscribers.read permission">
          Forwarding settings and this test name real subscribers, so they need the subscribers.read permission as well as testphone.read.
        </Empty>
      </Card>
    );

  return (
    <div className="space-y-5">
      <Card>
        <CardHeader
          title="Supplementary services"
          description="Answers one question: was a subscriber's call forward saved, and does the network apply it? Show settings only reads (what the Ut/XCAP server holds and whether it is in force). Run test sets forward-all to test line B for a few seconds, calls the subscriber from test line A through the network, looks for the diversion in the SIP messages, checks that line B got the call, and always puts the original settings back."
        />
        <div className="grid min-w-0 gap-4 px-4 py-4 md:grid-cols-2">
          <Field
            label="Subscriber"
            hint="The subscriber whose forwarding to check. Show settings changes and calls nothing. Run test changes this subscriber's forwarding for about 15 seconds and calls their number."
          >
            <SubscriberPicker value={msisdn} onChange={setMsisdn} invalid={touched && !!err} showRegistered />
          </Field>
          <Field
            label="Seconds the test call may ring"
            hint={`${servicesLimits.ringMin} to ${servicesLimits.ringMax}. Only matters when forwarding does NOT work: the subscriber's own phone then rings this long before the test cancels the call.`}
          >
            <Input
              type="number"
              min={servicesLimits.ringMin}
              max={servicesLimits.ringMax}
              value={ring}
              disabled={active}
              onChange={(e) => setRing(e.target.value === "" ? 0 : Number(e.target.value))}
            />
          </Field>
        </div>
        <div className="flex flex-wrap items-center gap-3 border-t border-line px-4 py-3">
          <Button
            size="sm"
            disabled={!imsi || loading}
            loading={view.isFetching}
            title="Reads the subscriber's settings from the Ut/XCAP store and asks the Ut server for them. Changes nothing, calls nobody."
            onClick={() => {
              setTouched(true);
              if (imsi) {
                setViewImsi(imsi);
                if (viewImsi === imsi) void view.refetch();
              }
            }}
          >
            <Eye className="size-3.5" /> Show settings
          </Button>
          {canRun && (
            <Button
              variant="primary"
              size="sm"
              loading={start.isPending}
              disabled={active || busy || (touched && !!err)}
              title={
                busy
                  ? "A test run or call is in progress: start this once it ends"
                  : "Sets forward-all to test line B, calls the subscriber from line A, checks the diversion, restores the settings"
              }
              onClick={() => {
                setTouched(true);
                if (!err) start.mutate();
              }}
            >
              <FlaskConical className="size-3.5" /> Run test
            </Button>
          )}
          {active && test && manage && (
            <Button
              variant="danger"
              size="sm"
              loading={cancel.isPending}
              title="Stops the test; the original settings are still put back"
              onClick={() => cancel.mutate(test.id)}
            >
              <Square className="size-3.5" /> Cancel
            </Button>
          )}
          {!canRun && (
            <span className="text-[12.5px] text-fg-muted">
              Running the test changes the subscriber's settings, so it needs testphone.manage and subscribers.write.
            </span>
          )}
          {msisdn && notFound && <span className="text-[12.5px] text-err">No subscriber has this number.</span>}
          {touched && err && <span className="text-[12.5px] text-err">{err}</span>}
        </div>
      </Card>

      {status.data?.pending_restore && (
        <Callout tone="warn" title="A subscriber's settings were changed by a test and not put back">
          <p>
            An earlier test stopped before it could restore the subscriber's forwarding settings (the service was restarted, or the
            restore failed). Restore settings puts the saved copy back; it never overwrites a change made since by the subscriber's
            phone or an administrator.
          </p>
          {manage && can("subscribers.write") && (
            <div className="mt-2">
              <Button size="sm" loading={restore.isPending} onClick={() => restore.mutate()}>
                <RotateCcw className="size-3.5" /> Restore settings
              </Button>
            </div>
          )}
        </Callout>
      )}

      <ErrorBox error={status.error} />
      {test && <TestResult test={test} openRun={openRun} />}

      {viewImsi && (
        <>
          <ErrorBox error={view.error} />
          {view.isPending && view.fetchStatus !== "idle" && (
            <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
              <Spinner /> Reading the settings…
            </Card>
          )}
          {view.data && <ForwardingCard v={view.data} />}
        </>
      )}
      {!test && !viewImsi && (
        <Card>
          <Empty title="Nothing checked yet">
            Pick a subscriber and press Show settings to see what their forwarding is, or Run test to prove the network applies it.
          </Empty>
        </Card>
      )}
    </div>
  );
}

function ForwardingCard({ v }: { v: ForwardingView }) {
  return (
    <Card>
      <CardHeader
        title="Forwarding settings"
        description="What the Ut (XCAP) server holds for this subscriber: the same document a phone reads and writes when its user sets call forwarding. A rule is in force only when the rule is on, holds a number, the subscriber's forwarding service is on, and MMTel is on in this IMS."
        actions={<Badge tone={v.in_force ? "ok" : "neutral"}>{v.in_force ? "Forwarding in force" : "No forwarding in force"}</Badge>}
      />
      <div className="space-y-4 px-4 py-4">
        <Callout tone={v.in_force ? "info" : "warn"} title="Result">
          {v.verdict}
        </Callout>
        <div className="overflow-x-auto">
          <Table>
            <thead>
              <tr>
                <Th title="Which diversion: unconditional, busy, no reply, not reachable, not logged in">Rule</Th>
                <Th title="In force: the network applies it. Not in force: a number is stored but something stops it. Not set: nothing stored.">State</Th>
                <Th title="The forward-to number or URI stored in the document">Forwards to</Th>
                <Th title="Why a rule is not in force, or when it applies">Note</Th>
              </tr>
            </thead>
            <tbody>
              {v.rows.map((r) => (
                <tr key={r.service}>
                  <Td>
                    <span className="font-medium">{r.service}</span> <span className="text-fg-muted">{r.label}</span>
                  </Td>
                  <Td>
                    <Badge tone={forwardTone(r)}>{forwardLabel(r)}</Badge>
                  </Td>
                  <Td className="mono">{r.target || ""}</Td>
                  <Td className="text-fg-muted">{r.note}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        </div>
        <dl className="grid gap-x-6 gap-y-2 text-[12.5px] md:grid-cols-2">
          <Fact label="Document" hint="Whether anything has ever been saved for this subscriber">
            {v.exists ? `saved, version ${v.version}` : "none saved yet"}
          </Fact>
          <Fact label="Last changed by" hint="Who saved the document last: a phone over XCAP, or EasyIMS">
            {changedByText(v.updated_by)}
            {v.updated_at ? `, ${ago(v.updated_at)}` : ""}
          </Fact>
          <Fact label="Phone has used Ut" hint="Whether any phone has ever asked the Ut server for this subscriber's settings. If not, the phone's setting never reached EasyIMS (the handset may keep it itself or use another route)">
            {phoneHasUsedUt(v)
              ? `yes${v.last_ut_at ? `, last ${ago(v.last_ut_at)}` : ""}${v.last_ut_ip ? ` from ${v.last_ut_ip}` : ""}${v.last_ut_agent ? ` (${v.last_ut_agent})` : ""}`
              : "never"}
          </Fact>
          <Fact label="Forwarding service" hint="The subscriber's own switch for all forwarding rules, and the network-wide switch in MMTel, Services">
            {v.service_on ? "on" : "off"} for this subscriber; {v.network_on ? "on" : "off"} in this IMS
          </Fact>
          <Fact label="No-reply time" hint="Seconds of ringing before a forward on no answer">
            {v.no_reply_timer} s
          </Fact>
        </dl>
        {v.blocks.length > 0 && (
          <div>
            <p className="label-caps mb-1">Other settings that change calls</p>
            <ul className="list-disc space-y-0.5 pl-5 text-[12.5px] text-fg-muted">
              {v.blocks.map((b) => (
                <li key={b}>{b}</li>
              ))}
            </ul>
          </div>
        )}
        <div>
          <p className="label-caps mb-1" title="A real XCAP GET of the whole document, sent from this host to the Ut server">
            XCAP GET from this host
          </p>
          <p className="text-[12.5px] text-fg-muted">
            {v.ut.checked ? `HTTP ${v.ut.status || "no answer"}: ` : ""}
            {v.ut.note}
          </p>
          {v.ut.url && <p className="mono mt-1 break-all text-[11.5px] text-fg-muted">{v.ut.url}</p>}
        </div>
        {v.history.length > 0 && (
          <div>
            <p className="label-caps mb-1" title="The last saved versions of the document, newest first">
              Recent changes
            </p>
            <ul className="space-y-0.5 text-[12.5px]">
              {v.history.map((h) => (
                <li key={h.version} className="flex flex-wrap gap-x-2">
                  <span className="text-fg-muted" title={fmtTime(h.at)}>
                    v{h.version}, {ago(h.at)}
                  </span>
                  <span>{changedByText(`${h.source}:${h.actor}`)}:</span>
                  <span className="text-fg-muted">{h.summary}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
        <details>
          <summary className="label-caps cursor-pointer" title="The simservs document as stored (TS 24.623)">
            The document
          </summary>
          <pre className="mono mt-1.5 max-h-80 overflow-auto rounded-md border border-line bg-surface-1 p-3 text-[11.5px]">{v.xml}</pre>
        </details>
      </div>
    </Card>
  );
}

function Fact({ label, hint, children }: { label: string; hint: string; children: React.ReactNode }) {
  return (
    <div title={hint}>
      <dt className="label-caps">{label}</dt>
      <dd className="mt-0.5">{children}</dd>
    </div>
  );
}

function TestResult({ test, openRun }: { test: ServicesTestState; openRun: (id: number) => void }) {
  const rows = evidenceRows(test.evidence);
  return (
    <Card>
      <CardHeader
        title="Services test"
        description="Each step with its result. Setting the forward goes through EasyIMS's own store, the one the Ut server serves (a phone's XCAP PUT needs the subscriber's own registration or Ut password, which a test cannot have); the read-back step then asks the Ut server over XCAP. The call itself is real SIP through the P-CSCF, I-CSCF, S-CSCF and the TAS."
        actions={
          <div className="flex items-center gap-2">
            {test.active && <Dot tone="accent" pulse />}
            <Badge tone={servicesStateTone(test)}>{servicesStateLabel(test)}</Badge>
          </div>
        }
      />
      <div className="space-y-4 px-4 py-4">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[12.5px] text-fg-muted">
          <span title="The subscriber under test">
            Subscriber <span className="mono text-fg">{test.msisdn}</span>
          </span>
          <span title="When the test started">{ago(test.started_at)}</span>
          <span title="How far the test is">{servicesProgress(test.steps)}</span>
          {test.current && <span className="text-fg">Now: {test.current}</span>}
        </div>
        {!test.active && test.error && <Callout tone="err" title="Why it failed">{test.error}</Callout>}
        <Callout tone={test.restored || test.active ? "info" : "err"} title="Subscriber's settings">
          {restoreText(test)}
        </Callout>
        <StepTable steps={test.steps} />
        {rows.length > 0 && (
          <div>
            <p className="label-caps mb-1.5" title="What the SIP messages showed. Any one of these proves the network diverted the call.">
              Evidence of the diversion
            </p>
            <ul className="divide-y divide-line rounded-md border border-line bg-surface-1 text-[12.5px]">
              {rows.map((r) => (
                <li key={r.label} className="flex flex-wrap items-center gap-x-3 px-3 py-1.5">
                  <Badge tone={r.ok ? "ok" : "neutral"}>{r.ok ? "seen" : "absent"}</Badge>
                  <span>{r.label}</span>
                  <span className="mono break-all text-fg-muted">{r.value}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
        {test.run_id ? (
          <Button size="sm" onClick={() => openRun(test.run_id!)} title="Opens the run in Runs: the SIP messages both test lines sent and received, and a link to the SIP trace where it captured the call">
            Open the run: SIP messages and trace
          </Button>
        ) : null}
      </div>
    </Card>
  );
}
