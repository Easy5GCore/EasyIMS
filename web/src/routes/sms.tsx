import { useDeferredValue, useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useBlocker, useSearch } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  ExternalLink,
  Eye,
  FileCog,
  FileDiff,
  Gauge,
  History,
  Inbox,
  ListOrdered,
  ListPlus,
  MessageSquareText,
  Play,
  RefreshCw,
  Save,
  Send,
  Settings2,
  SlidersHorizontal,
  ShieldAlert,
  Trash2,
  Undo2,
  Users,
} from "lucide-react";
import { api, errorMessage, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, fmtDuration, fmtRelative, fmtTime } from "@/lib/utils";
import { smsCost } from "@/lib/sms";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Dialog,
  Dot,
  Empty,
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
  Tip,
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";
import { DeployStep, ReviewStep } from "@/components/config/SiteDeploy";
import { useJob } from "@/components/config/JobProgress";
import { ListsSection, SendHistorySection, SendLimitsSection, SendSection } from "@/routes/sms-send";

type SMSC = Schemas["SMSC"];
type SMSState = Schemas["SMSState"];
type SMSStatus = Schemas["SMSStatus"];
type Message = Schemas["SMSMessage"];
type Registration = Schemas["SMSRegistration"];
type Site = Schemas["Site"];
type Tone = "ok" | "warn" | "err" | "neutral" | "info";

const sections = [
  { key: "overview", title: "Overview", icon: Gauge },
  { key: "messages", title: "Messages", icon: Inbox },
  { key: "queue", title: "Queue", icon: ListOrdered },
  { key: "registrations", title: "Registered phones", icon: Users },
  { key: "send", title: "Send SMS", icon: Send },
  { key: "sends", title: "Send history", icon: History },
  { key: "lists", title: "Recipient lists", icon: ListPlus },
  { key: "limits", title: "Send limits", icon: SlidersHorizontal },
  { key: "test", title: "Send a test SMS", icon: Send },
  { key: "settings", title: "Settings", icon: Settings2 },
  { key: "review", title: "Review", icon: FileDiff },
  { key: "deploy", title: "Deploy", icon: Play },
] as const;
type SectionKey = (typeof sections)[number]["key"];

const SMS_DASHBOARD = "easyims-sms";

/** validateSMSSearch: /sms?section=queue opens a section. */
export function validateSMSSearch(s: Record<string, unknown>): { section?: string } {
  return typeof s.section === "string" ? { section: s.section } : {};
}

/* ---------- message states ---------- */

const statusInfo: Record<Message["status"], { label: string; tone: Tone; hint: string }> = {
  QUEUED: { label: "Queued", tone: "info", hint: "Accepted; delivery starts in a moment." },
  DISPATCHED: { label: "Sending", tone: "info", hint: "Sent towards the phone; waiting for its answer." },
  WAIT_TIMER: { label: "Waiting: retry", tone: "warn", hint: "Delivery failed; the SMSC tries again at the next retry time." },
  WAIT_EVENT: { label: "Waiting: phone", tone: "warn", hint: "The phone is not registered for SMS; delivery starts when it registers or has memory again." },
  WAIT_TIMER_EVENT: { label: "Waiting", tone: "warn", hint: "Waiting for the next retry or for the phone to register, whichever comes first." },
  DELIVERED: { label: "Delivered", tone: "ok", hint: "The phone accepted the message." },
  FAILED: { label: "Failed", tone: "err", hint: "The SMSC gave up on the message." },
  EXPIRED: { label: "Expired", tone: "err", hint: "The message waited longer than the queue lifetime and was dropped." },
};
const finalStates = new Set<Message["status"]>(["DELIVERED", "FAILED", "EXPIRED"]);

function StatusBadge({ m }: { m: Message }) {
  const s = statusInfo[m.status] ?? { label: m.status, tone: "neutral" as Tone, hint: "" };
  return (
    <Tip content={s.hint}>
      <span>
        <Badge tone={s.tone}>
          <Dot tone={s.tone} /> {s.label}
        </Badge>
      </span>
    </Tip>
  );
}

/** fmtIn says how long until a future time ("in 4m"). */
function fmtIn(ts?: string) {
  if (!ts) return "—";
  const s = Math.round((new Date(ts).getTime() - Date.now()) / 1000);
  if (isNaN(s)) return "—";
  if (s <= 0) return "now";
  return `in ${fmtDuration(s)}`;
}

const iface = (v: string) =>
  ({ sip3gpp: "IMS", smpp: "SMPP", internal: "SMSC", sgd: "SGd" } as Record<string, string>)[v.split(/[:\s]/)[0]] ?? v;

const number = (n: string) => (n && /^\d+$/.test(n) ? `+${n}` : n || "—");

/* ---------- Page ---------- */

export function SMSPage() {
  const can = useCan();
  const writable = can("config.write");
  const qc = useQueryClient();
  const search = useSearch({ strict: false }) as { section?: string };
  const linked = sections.find((s) => s.key === search.section && s.key !== "review" && s.key !== "deploy")?.key;
  const st = useQuery({ queryKey: ["sms"], queryFn: () => unwrap(api.GET("/sms")) });
  const status = useQuery({
    queryKey: ["sms-status"],
    queryFn: () => unwrap(api.GET("/sms/status")),
    refetchInterval: 10_000,
  });
  const [work, setWork] = useState<SMSC>();
  const [base, setBase] = useState<string>();
  const [section, setSection] = useState<SectionKey>(linked ?? "overview");
  const [jobId, setJobId] = useState<number>();
  const [toReview, setToReview] = useState(false);

  const load = (c: SMSC) => {
    const { $schema: _s, ...rest } = c as SMSC & { $schema?: string };
    setWork(rest);
    setBase(canon(rest));
  };
  useEffect(() => {
    if (st.data && !work) load(st.data.smsc);
  }, [st.data, work]);
  const dirty = useMemo(() => !!work && base !== undefined && canon(work) !== base, [work, base]);

  const save = useMutation({
    mutationFn: (c: SMSC) => unwrap(api.PUT("/sms", { body: c })),
    onSuccess: (d) => {
      qc.setQueryData(["sms"], d);
      load(d.smsc);
      void qc.invalidateQueries({ queryKey: ["ims-site"] });
    },
  });
  const deploy = useMutation({
    mutationFn: (overwrite: string[]) =>
      unwrap(api.POST("/sms/deploy", { params: { query: overwrite.length ? { overwrite } : {} } })),
    onSuccess: (r) => {
      setJobId(r.job_id);
      setSection("deploy");
    },
  });
  const blocker = useBlocker({
    shouldBlockFn: () => dirty,
    enableBeforeUnload: () => dirty,
    disabled: !dirty,
    withResolver: true,
  });

  if (!work || !st.data) {
    return (
      <Page>
        <ErrorBox error={st.error} />
        {!st.error && <Spinner />}
      </Page>
    );
  }
  const state: SMSState = st.data;
  const set = (fn: (c: SMSC) => void) =>
    setWork((cur) => {
      const next = structuredClone(cur!);
      fn(next);
      return next;
    });
  const review = async () => {
    setToReview(true);
    try {
      if (dirty) await save.mutateAsync(work);
      setSection("review");
    } catch {
      /* the ErrorBox shows why */
    } finally {
      setToReview(false);
    }
  };
  const saved = state.smsc;
  const builtin = saved.enabled && saved.mode === "builtin";
  const live = state.deployed && builtin;

  return (
    <Page>
      <PageHeader
        icon={<MessageSquareText className="size-4.5" />}
        title="SMS"
        description="SMS over IMS: phones send and receive SMS as SIP MESSAGE, which the S-CSCF relays to the SMSC. The built-in SMSC stores each message until the recipient's phone is registered, delivers it, and keeps a log. Settings are part of the IMS site; nothing is live until it is deployed."
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {state.deployed ? (
              state.applied ? (
                <Badge tone="ok">deployed</Badge>
              ) : (
                <Badge tone="warn">saved, not deployed</Badge>
              )
            ) : (
              <Badge>not deployed</Badge>
            )}
            {!writable && <Badge>read-only</Badge>}
            <HistoryButton kind="site" />
            {dirty && (
              <Badge tone="warn">
                <Dot tone="warn" /> unsaved changes
              </Badge>
            )}
            {writable && dirty && (
              <Button variant="ghost" size="sm" onClick={() => load(saved)} disabled={save.isPending}>
                <Undo2 className="size-3.5" /> Discard
              </Button>
            )}
            {writable && (
              <Button
                variant="outline"
                size="sm"
                disabled={!dirty}
                loading={save.isPending && !toReview}
                onClick={() =>
                  save.mutate(work, { onSuccess: () => toast.success("Saved. Deploy to make the changes live.") })
                }
              >
                <Save className="size-3.5" /> Save
              </Button>
            )}
            {writable && (
              <Button
                variant="primary"
                size="sm"
                disabled={deploy.isPending || section === "review"}
                loading={toReview}
                onClick={() => void review()}
              >
                <Play className="size-3.5" /> Deploy
              </Button>
            )}
          </div>
        }
      />
      <ErrorBox error={save.error} className="mb-4" />
      {state.problems.length > 0 && (
        <Callout tone="warn" title="The saved SMS settings have problems" className="mb-4">
          <ul className="list-disc space-y-0.5 pl-5">
            {state.problems.map((p) => (
              <li key={p}>
                <button type="button" className="text-left hover:underline" onClick={() => setSection("settings")}>
                  {p}
                </button>
              </li>
            ))}
          </ul>
          <p className="mt-1.5 text-xs text-fg-muted">Deployment refuses settings with problems.</p>
        </Callout>
      )}

      <div className="grid gap-5 lg:grid-cols-[220px_1fr]">
        <nav className="space-y-0.5" aria-label="SMS sections">
          {sections.map((s) => {
            const Icon = s.icon;
            const disabled =
              (s.key === "deploy" && !jobId) ||
              deploy.isPending ||
              (s.key === "review" && (save.isPending || !writable));
            return (
              <button
                key={s.key}
                type="button"
                disabled={disabled}
                onClick={() => (s.key === "review" ? void review() : setSection(s.key))}
                className={cn(
                  "flex w-full items-center gap-2.5 rounded-md px-3 py-2 text-left text-[13px] transition-colors disabled:opacity-40",
                  (s.key === "settings" || s.key === "send") && "mt-3",
                  section === s.key ? "bg-surface-3 font-medium text-fg" : "text-fg-muted hover:bg-surface-2 hover:text-fg",
                )}
              >
                <Icon className="size-3.5" />
                <span className="flex-1">{s.title}</span>
                {s.key === "queue" && !!status.data?.status?.waiting && (
                  <span className="text-[11px] text-warn tabular-nums">{status.data.status.waiting}</span>
                )}
                {s.key === "settings" && state.problems.length > 0 && <Dot tone="warn" />}
              </button>
            );
          })}
        </nav>

        <div className="min-w-0">
          {section === "overview" && (
            <OverviewSection state={state} status={status.data} fetching={status.isFetching} goto={setSection} />
          )}
          {["messages", "queue", "registrations", "send", "sends", "lists", "limits", "test"].includes(section) && !live && (
            <NotRunning state={state} goto={setSection} />
          )}
          {section === "messages" && live && <MessagesSection />}
          {section === "queue" && live && <QueueSection />}
          {section === "registrations" && live && <RegistrationsSection />}
          {section === "send" && live && <SendSection />}
          {section === "sends" && live && <SendHistorySection />}
          {section === "lists" && live && <ListsSection />}
          {section === "limits" && live && <SendLimitsSection />}
          {section === "test" && live && <TestSection smsc={saved} />}
          {section === "settings" && (
            <fieldset disabled={!writable} className="min-w-0 space-y-4">
              <SettingsSection c={work} set={set} state={state} />
            </fieldset>
          )}
          {section === "review" && (
            <ReviewSection
              writable={writable}
              problems={state.problems}
              deploying={deploy.isPending}
              onDeploy={(o) => deploy.mutate(o)}
              error={deploy.error}
            />
          )}
          {section === "deploy" && <DeploySection jobId={jobId} onBack={() => void review()} />}
        </div>
      </div>

      <Confirm
        open={blocker.status === "blocked"}
        onOpenChange={(v) => !v && blocker.reset?.()}
        title="Leave without saving?"
        confirmLabel="Discard changes"
        danger
        onConfirm={() => blocker.proceed?.()}
      >
        Your SMS changes are not saved and will be lost.
      </Confirm>
    </Page>
  );
}

/** canon is a stable string of the settings, to tell whether they changed. */
function canon(c: SMSC) {
  const o = c as Record<string, unknown>;
  return JSON.stringify(Object.keys(o).filter((k) => k !== "$schema").sort().map((k) => [k, o[k]]));
}

function NotRunning({ state, goto }: { state: SMSState; goto: (s: SectionKey) => void }) {
  const c = state.smsc;
  const why = !c.enabled
    ? "SMS over IMS is turned off."
    : c.mode === "external"
      ? `SMS goes to an external SMSC (${c.ip}:${c.port}); its messages and queue are kept there.`
      : !state.deployed
        ? "The IMS has not been deployed yet."
        : "";
  return (
    <Card>
      <Empty icon={<MessageSquareText className="size-6" />} title="The built-in SMSC is not running">
        {why || "Deploy the saved settings to start it."}{" "}
        <button type="button" className="text-accent hover:underline" onClick={() => goto("settings")}>
          Open the settings
        </button>
      </Empty>
    </Card>
  );
}

/* ---------- Overview ---------- */

function Stat({
  label,
  tone,
  value,
  detail,
  className,
}: {
  label: string;
  tone?: Tone;
  value: ReactNode;
  detail?: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("min-w-0 border-line px-4 py-3", className)}>
      <div className="text-[11.5px] text-fg-muted">{label}</div>
      <div className="mt-0.5 flex items-center gap-2">
        {tone && <Dot tone={tone} />}
        <span className="truncate text-[15px] font-semibold tabular-nums">{value}</span>
      </div>
      {detail && <div className="mt-0.5 truncate text-[11.5px] text-fg-muted">{detail}</div>}
    </div>
  );
}

function GrafanaLink() {
  const can = useCan();
  const q = useQuery({
    queryKey: ["observability"],
    queryFn: () => unwrap(api.GET("/observability")),
    enabled: can("services.read"),
    staleTime: 60_000,
  });
  const board = q.data?.dashboards.find((b) => b.uid === SMS_DASHBOARD);
  if (!q.data?.enabled || !board || !q.data.status?.grafana.up) return null;
  return (
    <a
      href={board.url}
      target="_blank"
      rel="noopener"
      title={board.description}
      className="inline-flex h-7 items-center justify-center gap-1.5 rounded-md border border-line bg-surface px-2.5 text-xs font-medium whitespace-nowrap text-fg shadow-xs transition-colors hover:bg-surface-3"
    >
      <ExternalLink className="size-3.5" /> {board.title} in Grafana
    </a>
  );
}

function OverviewSection({
  state,
  status,
  fetching,
  goto,
}: {
  state: SMSState;
  status?: SMSStatus;
  fetching: boolean;
  goto: (s: SectionKey) => void;
}) {
  const c = state.smsc;
  const s = status?.status;
  const smsc: { tone: Tone; value: string; detail?: string } = !c.enabled
    ? { tone: "neutral", value: "Off", detail: "SMS over IMS is turned off" }
    : c.mode === "external"
      ? { tone: "neutral", value: "External", detail: `${c.ip}:${c.port}` }
      : status?.running
        ? { tone: "ok", value: "Running", detail: s?.version }
        : { tone: state.deployed ? "err" : "neutral", value: state.deployed ? "Not running" : "Not deployed", detail: status?.error };
  return (
    <div className="space-y-4">
      {!state.deployed && (
        <Callout tone="info" title="The IMS has not been deployed yet">
          SMS settings are deployed with the rest of the IMS site, from this page or from{" "}
          <Link to="/ims" className="text-accent hover:underline">
            IMS setup
          </Link>
          .
        </Callout>
      )}
      <Card>
        <CardHeader
          title="SMSC"
          description="Live state of the built-in SMSC, refreshed every 10 seconds."
          actions={
            <>
              {fetching && <Spinner className="size-3.5" />}
              <GrafanaLink />
            </>
          }
        />
        <div className="grid grid-cols-2 lg:grid-cols-5">
          <Stat label="SMSC" tone={smsc.tone} value={smsc.value} detail={smsc.detail} className="border-r" />
          <Stat className="lg:border-r" label="Uptime" value={s ? fmtDuration(s.uptime_sec) : "—"} />
          <Stat
            className="border-t border-r lg:border-t-0"
            label="Waiting"
            tone={s ? (s.waiting ? "warn" : "ok") : undefined}
            value={s ? s.waiting : "—"}
            detail={
              s?.waiting ? (
                <button type="button" className="text-accent hover:underline" onClick={() => goto("queue")}>
                  see the queue
                </button>
              ) : (
                "in the queue"
              )
            }
          />
          <Stat
            className="border-t lg:border-t-0 lg:border-r"
            label="Delivered / failed"
            value={s ? `${s.delivered} / ${s.failed + s.expired}` : "—"}
            detail="in the log (failed includes expired)"
          />
          <Stat
            className="border-t lg:border-t-0"
            label="Phones registered for SMS"
            value={s ? s.registered : "—"}
            detail={
              <button type="button" className="text-accent hover:underline" onClick={() => goto("registrations")}>
                see which
              </button>
            }
          />
        </div>
      </Card>
      <Card>
        <CardHeader title="How SMS flows" description="What happens to a message, and where each step shows up." />
        <ol className="list-decimal space-y-1.5 py-3 pr-4 pl-9 text-[13px] text-fg/90">
          <li>
            The sender's phone sends a SIP MESSAGE with the SMS inside (<span className="mono">application/vnd.3gpp.sms</span>).
            The S-CSCF relays it to the SMSC, which answers <span className="mono">202 Accepted</span> and then sends
            the phone a submit report: the phone shows the message as sent.
          </li>
          <li>
            The SMSC looks the recipient up among the phones that registered for SMS. A phone that is not registered
            leaves the message in the <b>queue</b>; it is delivered as soon as the phone registers, or at the next retry,
            for up to {c.queue_hours ?? 168} hours.
          </li>
          <li>
            The SMSC sends the message to the recipient's phone through the S-CSCF and P-CSCF. When the phone answers
            <span className="mono"> 200 OK</span> the message is <b>delivered</b>; the phone then sends its own delivery report.
          </li>
          <li>
            Each MESSAGE shows up in the{" "}
            <Link to="/trace" className="text-accent hover:underline">
              call trace
            </Link>{" "}
            with its RP and TP layers decoded; message text is never stored in traces.
          </li>
        </ol>
      </Card>
    </div>
  );
}

/* ---------- Messages ---------- */

function MessagesSection() {
  const [numberFilter, setNumberFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState<"" | "waiting" | "delivered" | "failed">("");
  const deferred = useDeferredValue(numberFilter.replace(/[^\d]/g, ""));
  const [open, setOpen] = useState<Message>();
  const q = useQuery({
    queryKey: ["sms-messages", deferred, statusFilter],
    queryFn: () =>
      unwrap(
        api.GET("/sms/messages", {
          params: { query: { limit: 200, ...(deferred ? { number: deferred } : {}), ...(statusFilter ? { status: statusFilter } : {}) } },
        }),
      ),
    refetchInterval: 10_000,
  });
  return (
    <Card>
      <CardHeader
        title="Messages"
        description="The newest 200 messages, newest first. Text is hidden; opening a message shows its details."
        actions={
          <>
            <Input
              placeholder="Number"
              value={numberFilter}
              onChange={(e) => setNumberFilter(e.target.value)}
              className="h-7 w-36 text-xs"
              aria-label="Filter by number"
            />
            <Segmented
              value={statusFilter}
              onChange={setStatusFilter}
              options={[
                { value: "", label: "All" },
                { value: "waiting", label: "Waiting" },
                { value: "delivered", label: "Delivered" },
                { value: "failed", label: "Failed" },
              ]}
            />
            {q.isFetching && <Spinner className="size-3.5" />}
          </>
        }
      />
      <ErrorBox error={q.error} className="m-3" />
      {q.data && q.data.length === 0 ? (
        <Empty icon={<Inbox className="size-6" />} title="No messages">
          {deferred || statusFilter ? "No message matches the filter." : "Messages appear here once phones send SMS."}
        </Empty>
      ) : (
        <MessageTable rows={q.data ?? []} onOpen={setOpen} />
      )}
      {open && <MessageDialog m={open} onClose={() => setOpen(undefined)} />}
    </Card>
  );
}

function MessageTable({ rows, onOpen, queue }: { rows: Message[]; onOpen: (m: Message) => void; queue?: boolean }) {
  return (
    <Table>
      <thead>
        <tr>
          <Th>{queue ? "Submitted" : "Time"}</Th>
          <Th>From</Th>
          <Th>To</Th>
          <Th>State</Th>
          {queue ? <Th>Next retry</Th> : <Th className="hidden md:table-cell">Path</Th>}
          <Th className="hidden lg:table-cell">{queue ? "Why" : "Size"}</Th>
        </tr>
      </thead>
      <tbody>
        {rows.map((m) => (
          <tr key={m.id} className="cursor-pointer hover:bg-surface-2" onClick={() => onOpen(m)}>
            <Td className="whitespace-nowrap" title={fmtTime(m.submitted_at)}>
              {fmtRelative(m.submitted_at)}
            </Td>
            <Td className="mono">{number(m.from)}</Td>
            <Td className="mono">
              {number(m.to)}
              {m.kind === "status_report" && (
                <Badge className="ml-1.5" title="A status report the SMSC sent to the sender">
                  report
                </Badge>
              )}
            </Td>
            <Td>
              <StatusBadge m={m} />
            </Td>
            {queue ? (
              <Td className="whitespace-nowrap" title={fmtTime(m.next_retry_at)}>
                {fmtIn(m.next_retry_at)} · {m.retries} {m.retries === 1 ? "try" : "tries"}
              </Td>
            ) : (
              <Td className="hidden whitespace-nowrap md:table-cell">
                {iface(m.origin)} → {m.egress ? iface(m.egress) : "…"}
              </Td>
            )}
            <Td className="hidden text-fg-muted lg:table-cell">
              {queue
                ? m.reason || "—"
                : m.kind === "status_report"
                  ? "—"
                  : `${m.label ? `${m.label} · ` : ""}${m.length} ${m.encoding === "binary" ? "bytes" : "chars"}${m.segment ? ` · part ${m.segment}` : ""}`}
            </Td>
          </tr>
        ))}
      </tbody>
    </Table>
  );
}

function MessageDialog({ m: initial, onClose }: { m: Message; onClose: () => void }) {
  const can = useCan();
  const q = useQuery({
    queryKey: ["sms-message", initial.id],
    queryFn: () => unwrap(api.GET("/sms/messages/{id}", { params: { path: { id: initial.id } } })),
    initialData: initial,
    refetchInterval: (qq) => (qq.state.data && finalStates.has(qq.state.data.status) ? false : 3000),
  });
  const reports = useQuery({
    queryKey: ["sms-reports"],
    queryFn: () => unwrap(api.GET("/sms/delivery-reports", { params: { query: { limit: 500 } } })),
  });
  const reveal = useMutation({
    mutationFn: () => unwrap(api.POST("/sms/messages/{id}/reveal", { params: { path: { id: initial.id } } })),
  });
  const m = q.data ?? initial;
  const mine = (reports.data ?? []).filter((r) => r.message_id === m.id);
  const rows: [string, ReactNode][] = [
    ["Message ID", <span className="mono">{m.id}</span>],
    ["From", <span className="mono">{number(m.from)}</span>],
    ["To", <span className="mono">{number(m.to)}</span>],
    ["State", <StatusBadge m={m} />],
    ["Submitted", fmtTime(m.submitted_at)],
    ["Came in on", m.origin],
    ["Delivered", m.delivered_at ? `${fmtTime(m.delivered_at)} over ${m.egress}` : "—"],
    ...(!finalStates.has(m.status)
      ? ([
          ["Next retry", `${fmtIn(m.next_retry_at)} (${m.retries} ${m.retries === 1 ? "try" : "tries"} so far)`],
          ["Expires", fmtTime(m.expires_at)],
        ] as [string, ReactNode][])
      : []),
    ...(m.reason ? ([["Why", m.reason]] as [string, ReactNode][]) : []),
    ...(m.label
      ? ([["Kind", `${m.label} (WAP Push to port ${m.port}): the MMSC telling the phone a picture message waits`]] as [string, ReactNode][])
      : []),
    ["Size", `${m.length} ${m.encoding === "binary" ? "bytes" : "characters"} (${m.encoding})${m.segment ? `, part ${m.segment}` : ""}`],
    ["Status report", m.report_wanted ? "asked for" : "not asked for"],
  ];
  return (
    <Dialog open onOpenChange={(v) => !v && onClose()} title="Message" description={m.kind === "status_report" ? "A status report the SMSC generated for the sender" : undefined} wide>
      <table className="w-full text-[13px]">
        <tbody>
          {rows.map(([k, v]) => (
            <tr key={k} className="border-b border-line last:border-b-0">
              <td className="w-40 py-1.5 pr-3 align-top text-fg-muted">{k}</td>
              <td className="py-1.5 break-all">{v}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {mine.length > 0 && (
        <div className="mt-3 text-[12.5px]">
          <p className="font-medium">Delivery reports</p>
          <ul className="mt-1 space-y-0.5 text-fg-muted">
            {mine.map((r) => (
              <li key={r.id}>
                {fmtTime(r.reported_at)}: <span className="mono">{r.status}</span> over {r.interface}
              </li>
            ))}
          </ul>
        </div>
      )}
      <div className="mt-4 rounded-md border border-line bg-surface-2 p-3">
        {reveal.data ? (
          <>
            <p className="text-[12.5px] font-medium">Text</p>
            <p className="mt-1 text-[13px] whitespace-pre-wrap break-words">{reveal.data.text || "(empty)"}</p>
            <p className="mt-2 text-[11.5px] text-fg-subtle">This view was written to the audit log.</p>
          </>
        ) : can("sms.content") ? (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-[12.5px] text-fg-muted">
              <ShieldAlert className="mr-1 inline size-3.5 align-[-2px]" />
              The text is hidden. Showing it is written to the audit log with your name.
            </p>
            <Button size="sm" variant="outline" loading={reveal.isPending} onClick={() => reveal.mutate()}>
              <Eye className="size-3.5" /> Show text
            </Button>
          </div>
        ) : (
          <p className="text-[12.5px] text-fg-muted">
            The text is hidden. Reading message text needs the <span className="mono">sms.content</span> permission.
          </p>
        )}
        <ErrorBox error={reveal.error} className="mt-2" />
      </div>
    </Dialog>
  );
}

/* ---------- Queue ---------- */

function QueueSection() {
  const can = useCan();
  const manage = can("sms.manage");
  const qc = useQueryClient();
  const [open, setOpen] = useState<Message>();
  const [cancel, setCancel] = useState<Message>();
  const q = useQuery({
    queryKey: ["sms-queue"],
    queryFn: () => unwrap(api.GET("/sms/queue", { params: { query: { limit: 500 } } })),
    refetchInterval: 5_000,
  });
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["sms-queue"] });
    void qc.invalidateQueries({ queryKey: ["sms-status"] });
    void qc.invalidateQueries({ queryKey: ["sms-messages"] });
  };
  const retry = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/sms/queue/{id}/retry", { params: { path: { id } } })),
    onSuccess: () => {
      toast.success("Delivery is being tried now.");
      refresh();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const del = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/sms/queue/{id}", { params: { path: { id } } })),
    onSuccess: () => {
      toast.success("Message deleted.");
      setCancel(undefined);
      refresh();
    },
  });
  const rows = q.data ?? [];
  return (
    <Card>
      <CardHeader
        title="Queue"
        description="Messages waiting for delivery, next retry first. A message for a phone that is not registered waits until the phone registers; otherwise the SMSC retries with growing intervals until the queue lifetime ends."
        actions={q.isFetching && <Spinner className="size-3.5" />}
      />
      <ErrorBox error={q.error} className="m-3" />
      {q.data && rows.length === 0 ? (
        <Empty icon={<ListOrdered className="size-6" />} title="Nothing is waiting">
          Every message has been delivered or has failed.
        </Empty>
      ) : (
        <>
          <MessageTable rows={rows} onOpen={setOpen} queue />
          {manage && rows.length > 0 && (
            <p className="border-t border-line px-4 py-2 text-[12px] text-fg-muted">
              Open a message to retry it now or delete it.
            </p>
          )}
        </>
      )}
      {open && (
        <Dialog
          open
          onOpenChange={(v) => !v && setOpen(undefined)}
          title="Waiting message"
          footer={
            manage && (
              <>
                <Button variant="outline" size="sm" onClick={() => setCancel(open)}>
                  <Trash2 className="size-3.5" /> Delete
                </Button>
                <Button size="sm" variant="primary" loading={retry.isPending} onClick={() => retry.mutate(open.id, { onSuccess: () => setOpen(undefined) })}>
                  <RefreshCw className="size-3.5" /> Retry now
                </Button>
              </>
            )
          }
        >
          <p className="text-[13px]">
            <span className="mono">{number(open.from)}</span> → <span className="mono">{number(open.to)}</span>, submitted{" "}
            {fmtTime(open.submitted_at)}.
          </p>
          <p className="mt-1.5 text-[13px] text-fg-muted">
            {statusInfo[open.status]?.hint} {open.reason && `Last reason: ${open.reason}.`} Next retry {fmtIn(open.next_retry_at)};
            it expires {fmtTime(open.expires_at)}.
          </p>
        </Dialog>
      )}
      <Confirm
        open={!!cancel}
        onOpenChange={(v) => !v && setCancel(undefined)}
        title="Delete this message?"
        confirmLabel="Delete"
        danger
        loading={del.isPending}
        onConfirm={() => cancel && del.mutate(cancel.id, { onSuccess: () => setOpen(undefined) })}
      >
        The message to <span className="mono">{cancel && number(cancel.to)}</span> is removed from the queue and never
        delivered. The deletion is written to the audit log.
        <ErrorBox error={del.error} className="mt-2" />
      </Confirm>
    </Card>
  );
}

/* ---------- Registrations ---------- */

function RegistrationsSection() {
  const q = useQuery({
    queryKey: ["sms-registrations"],
    queryFn: () => unwrap(api.GET("/sms/registrations")),
    refetchInterval: 15_000,
  });
  const rows = (q.data ?? []).filter((r: Registration) => r.current);
  return (
    <Card>
      <CardHeader
        title="Phones registered for SMS"
        description="Phones the SMSC can deliver to now. The S-CSCF tells the SMSC about each registration with a third-party REGISTER (from the subscriber's iFC); messages for a phone not listed here wait in the queue."
        actions={q.isFetching && <Spinner className="size-3.5" />}
      />
      <ErrorBox error={q.error} className="m-3" />
      {q.data && rows.length === 0 ? (
        <Empty icon={<Users className="size-6" />} title="No phone is registered for SMS">
          Phones appear here when they register with the IMS. A phone that registers but is missing here has no SMS
          iFC: check its subscriber.
        </Empty>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>MSISDN</Th>
              <Th>IMSI</Th>
              <Th className="hidden lg:table-cell">Public identity</Th>
              <Th>Registration ends</Th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.aor + r.imsi}>
                <Td className="mono">{number(r.msisdn)}</Td>
                <Td className="mono">
                  {r.imsi ? (
                    <Link to="/subscribers/$imsi" params={{ imsi: r.imsi }} className="text-accent hover:underline">
                      {r.imsi}
                    </Link>
                  ) : (
                    "—"
                  )}
                </Td>
                <Td className="mono hidden break-all lg:table-cell">{r.aor}</Td>
                <Td className="whitespace-nowrap" title={fmtTime(r.expires)}>
                  {fmtIn(r.expires)}
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
    </Card>
  );
}

/* ---------- Test SMS ---------- */

function TestSection({ smsc }: { smsc: SMSC }) {
  const can = useCan();
  const [to, setTo] = useState("");
  const [from, setFrom] = useState("");
  const [text, setText] = useState("EasyIMS test message");
  const cost = smsCost(text);
  const send = useMutation({
    mutationFn: () => unwrap(api.POST("/sms/test", { body: { to: to.trim(), from: from.trim(), text } })),
  });
  const id = send.data?.message?.id;
  const track = useQuery({
    queryKey: ["sms-message", id],
    queryFn: () => unwrap(api.GET("/sms/messages/{id}", { params: { path: { id: id! } } })),
    enabled: !!id,
    refetchInterval: (q) => (q.state.data && finalStates.has(q.state.data.status) ? false : 1500),
  });
  const m = track.data ?? send.data?.message;
  if (!can("sms.manage"))
    return (
      <Callout tone="info" title="Sending test messages needs the sms.manage permission">
        Operators and administrators have it.
      </Callout>
    );
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Send a test SMS"
          description="EasyIMS hands the message to the SMSC over SMPP, the way an application would, and follows its delivery. The phone shows it from the sender number below."
        />
        <form
          className="grid gap-4 p-4 sm:grid-cols-2"
          onSubmit={(e) => {
            e.preventDefault();
            send.mutate();
          }}
        >
          <Field label="To" hint="The recipient's MSISDN, a national number, or + and the international number.">
            <Input className="mono" value={to} onChange={(e) => setTo(e.target.value)} placeholder="+15551234567" required />
          </Field>
          <Field label="From" hint={`Blank uses the service centre address (${smsc.sc_address}).`}>
            <Input className="mono" value={from} onChange={(e) => setFrom(e.target.value)} placeholder={smsc.sc_address} />
          </Field>
          <div className="sm:col-span-2">
            <Field
              label="Text"
              hint={
                text
                  ? `${cost.encoding === "gsm7" ? `${cost.units}/160 GSM characters` : `${cost.units} UCS-2 units`}, ${cost.parts} ${cost.parts === 1 ? "message" : "messages"}${cost.outside.length ? `; not in the GSM alphabet: ${cost.outside.slice(0, 8).join(" ")}` : ""}`
                  : "Up to 160 GSM characters fit in one message; other text goes as UCS-2, 70 per message or 67 per part."
              }
            >
              <Textarea rows={3} value={text} maxLength={670} onChange={(e) => setText(e.target.value)} required />
            </Field>
          </div>
          <div className="flex items-center gap-3 sm:col-span-2">
            <Button type="submit" variant="primary" loading={send.isPending} disabled={!to.trim() || !text}>
              <Send className="size-3.5" /> Send
            </Button>
            <p className="text-[12px] text-fg-subtle">Every test message is written to the audit log (without its text).</p>
          </div>
        </form>
        <ErrorBox error={send.error} className="mx-4 mb-4" />
      </Card>
      {send.data && (
        <Card>
          <CardHeader title="Delivery" description="Followed live until the message is delivered or fails." actions={track.isFetching && <Spinner className="size-3.5" />} />
          <div className="space-y-2 p-4 text-[13px]">
            <p>
              The SMSC accepted {send.data.parts === 1 ? "the message" : `${send.data.parts} parts`}.
            </p>
            {m ? (
              <>
                <div className="flex flex-wrap items-center gap-2">
                  <StatusBadge m={m} />
                  <span className="mono text-fg-muted">
                    {number(m.from)} → {number(m.to)}
                  </span>
                </div>
                {m.status === "DELIVERED" && <p className="text-ok">Delivered {fmtTime(m.delivered_at)}.</p>}
                {(m.status === "WAIT_EVENT" || m.status === "WAIT_TIMER_EVENT") && (
                  <p className="text-fg-muted">
                    The recipient's phone is not registered for SMS. The message waits in the queue and is delivered when
                    it registers.
                  </p>
                )}
                {m.reason && <p className="text-fg-muted">Reason: {m.reason}</p>}
              </>
            ) : (
              <p className="text-fg-muted">The SMSC has not recorded the message yet.</p>
            )}
          </div>
        </Card>
      )}
    </div>
  );
}

/* ---------- Settings ---------- */

const num = (v: string) => (v === "" ? 0 : Number(v));

function SettingsSection({ c, set, state }: { c: SMSC; set: (fn: (c: SMSC) => void) => void; state: SMSState }) {
  const builtin = c.mode !== "external";
  const n = (label: string, key: keyof SMSC, hint?: string) => (
    <Field label={label} hint={hint}>
      <Input
        type="number"
        value={(c[key] as number | undefined) ?? ""}
        onChange={(e) => set((x) => void ((x as Record<string, unknown>)[key] = num(e.target.value)))}
      />
    </Field>
  );
  return (
    <>
      <Card>
        <CardHeader
          title="SMS over IMS"
          description="When on, the S-CSCF relays every SMS MESSAGE from a phone to the SMSC, and each subscriber's iFC registers its phone with the SMSC."
          actions={<Switch checked={c.enabled} onCheckedChange={(v) => set((x) => void (x.enabled = v))} label="SMS over IMS" />}
        />
        {c.enabled && (
          <div className="space-y-4 p-4">
            <Segmented
              value={builtin ? "builtin" : "external"}
              onChange={(v) => set((x) => void (x.mode = v))}
              options={[
                { value: "builtin", label: "Built-in SMSC" },
                { value: "external", label: "External SMSC" },
              ]}
            />
            <p className="text-[12.5px] text-fg-muted">
              {builtin
                ? "EasyIMS runs the SMSC (VectorCore SMSC) on this host, on a loopback address. Messages, the queue and the log are on this page."
                : "The S-CSCF relays SMS to an SMSC or IP-SM-GW elsewhere. EasyIMS does not see its messages."}
            </p>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label={builtin ? "SIP address (loopback)" : "SMSC address"} hint={builtin ? "Where the S-CSCF reaches the SMSC; a loopback address such as 127.0.1.5." : "The SMSC's IP address."}>
                <Input className="mono" value={c.ip} onChange={(e) => set((x) => void (x.ip = e.target.value.trim()))} />
              </Field>
              {n(builtin ? "SIP port" : "SMSC port", "port")}
              {builtin && (
                <Field label="SIP transport">
                  <Select value={c.transport} onChange={(e) => set((x) => void (x.transport = e.target.value as SMSC["transport"]))}>
                    <option value="udp">UDP</option>
                    <option value="tcp">TCP</option>
                  </Select>
                </Field>
              )}
            </div>
          </div>
        )}
      </Card>
      {c.enabled && builtin && (
        <>
          <Card>
            <CardHeader title="Messages" description="The SMSC's own number, and how long it keeps messages." />
            <div className="grid gap-4 p-4 sm:grid-cols-2">
              <Field
                label="Service centre address"
                hint={`The SMSC's number (E.164 with +): the sender of status reports, and the default sender of test messages. National numbers use country code ${state.country_code || "1"} from the PSTN numbering plan.`}
              >
                <Input className="mono" value={c.sc_address ?? ""} onChange={(e) => set((x) => void (x.sc_address = e.target.value.trim()))} />
              </Field>
              {n("Queue lifetime (hours)", "queue_hours", "How long an undelivered message waits before it expires (1–8760).")}
              {n("Keep the log (days)", "retention_days", "Delivered, failed and expired messages are deleted after this many days; 0 keeps them forever.")}
              <Field label="Log level">
                <Select value={c.log_level} onChange={(e) => set((x) => void (x.log_level = e.target.value as SMSC["log_level"]))}>
                  {["debug", "info", "warn", "error"].map((v) => (
                    <option key={v}>{v}</option>
                  ))}
                </Select>
              </Field>
            </div>
          </Card>
          <Card>
            <CardHeader title="Delivery to phones" description="Headers on the MESSAGEs the SMSC sends to phones (TS 24.341)." />
            <div className="grid gap-4 p-4 sm:grid-cols-2">
              <div className="sm:col-span-2">
                <Field label="Accept-Contact" hint="Asks the S-CSCF for a contact registered for SMS over IP. Blank sends none.">
                  <Input className="mono" value={c.accept_contact ?? ""} onChange={(e) => set((x) => void (x.accept_contact = e.target.value))} />
                </Field>
              </div>
              <Field label="Request-Disposition of messages" hint="TS 24.341: no-fork, so the phone gets the message once.">
                <Select value={c.mt_request_disposition} onChange={(e) => set((x) => void (x.mt_request_disposition = e.target.value as SMSC["mt_request_disposition"]))}>
                  <option value="no-fork">no-fork</option>
                  <option value="fork">fork</option>
                </Select>
              </Field>
              <Field label="Request-Disposition of submit reports" hint="TS 24.341: fork.">
                <Select value={c.report_request_disposition} onChange={(e) => set((x) => void (x.report_request_disposition = e.target.value as SMSC["report_request_disposition"]))}>
                  <option value="fork">fork</option>
                  <option value="no-fork">no-fork</option>
                </Select>
              </Field>
            </div>
          </Card>
          <Card>
            <CardHeader title="Local ports" description="All on 127.0.0.1 or the SIP address: nothing of the SMSC is reachable from the network." />
            <div className="grid gap-4 p-4 sm:grid-cols-3">
              {n("API and metrics port", "api_port", "EasyIMS and Prometheus read the SMSC here.")}
              {n("SMPP port", "smpp_port", "EasyIMS sends test messages here.")}
              {n("Diameter port", "diameter_port", "Listens on the SIP address; no peers.")}
              {n("SMPP sessions", "smpp_max_connections")}
              {n("SMPP keep-alive (s)", "smpp_enquire_link")}
              {n("SMPP response timeout (s)", "smpp_response_timeout")}
            </div>
          </Card>
          <Callout tone="info" title="Every setting of the SMSC">
            These settings are rendered into <span className="mono">/etc/vectorcore-smsc/smsc.yaml</span>. To see the file,
            or edit it directly in Advanced mode, open{" "}
            <Link to="/config/$component" params={{ component: "smsc" }} className="text-accent hover:underline">
              <FileCog className="mr-0.5 inline size-3.5 align-[-2px]" />
              Configuration → SMSC
            </Link>
            .
          </Callout>
        </>
      )}
    </>
  );
}

/* ---------- Review and deploy ---------- */

function ReviewSection({
  writable,
  problems,
  deploying,
  onDeploy,
  error,
}: {
  writable: boolean;
  problems: string[];
  deploying: boolean;
  onDeploy: (overwrite: string[]) => void;
  error?: unknown;
}) {
  const q = useQuery({ queryKey: ["ims-site"], queryFn: () => unwrap(api.GET("/ims/site")), refetchOnMount: "always" });
  const site = useMemo<Site | undefined>(() => {
    if (!q.data) return undefined;
    const { $schema: _schema, ...rest } = q.data.site as Site & { $schema?: string };
    return rest;
  }, [q.data]);
  if (q.error) return <ErrorBox error={q.error} />;
  if (!q.data || !site || !q.isFetchedAfterMount)
    return (
      <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
        <Spinner /> Loading the saved site…
      </Card>
    );
  const missing = q.data.prerequisites.filter((p) => !p.installed);
  return (
    <div className="space-y-4">
      <Callout tone="info" title="Deploys the saved IMS site">
        The SMS settings are part of the IMS site. A change to the built-in SMSC alone restarts the SMSC and leaves the
        IMS running; turning SMS on or off, or changing the SMSC address, also changes the S-CSCF and the subscribers' iFC,
        and restarts the IMS services.
      </Callout>
      {problems.length > 0 && (
        <Callout tone="err" title="Fix the problems listed above first">
          Deployment refuses settings with problems.
        </Callout>
      )}
      {missing.length > 0 && (
        <Callout tone="warn" title="Software missing on this host">
          <ul className="list-disc pl-5">
            {missing.map((m) => (
              <li key={m.name}>
                {m.name}: {m.detail}
              </li>
            ))}
          </ul>
        </Callout>
      )}
      <ReviewStep
        site={site}
        canDeploy={writable && missing.length === 0}
        deploying={deploying}
        onDeploy={onDeploy}
        error={error}
        confirmTitle="Deploy the SMS settings?"
        confirmLead="Writes the files above."
        confirmNote="A restart of the SMSC keeps the messages in its queue."
      />
    </div>
  );
}

function DeploySection({ jobId, onBack }: { jobId?: number; onBack: () => void }) {
  const qc = useQueryClient();
  const { data: job } = useJob(jobId);
  const done = !!job?.finished_at;
  useEffect(() => {
    if (!done) return;
    for (const k of ["sms", "sms-status", "ims-site"]) void qc.invalidateQueries({ queryKey: [k] });
  }, [done, qc]);
  return <DeployStep jobId={jobId} onBack={onBack} successText="Deployed: SMS runs with the new settings." />;
}
