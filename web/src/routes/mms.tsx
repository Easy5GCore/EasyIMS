import { useDeferredValue, useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useBlocker, useSearch } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { renderSVG } from "uqr";
import {
  CheckCircle2,
  Copy,
  Download,
  Eye,
  FileCog,
  FileDiff,
  Gauge,
  Images,
  Inbox,
  Link2,
  Link2Off,
  Play,
  RefreshCw,
  Save,
  Send,
  Settings2,
  ShieldAlert,
  Smartphone,
  Trash2,
  Undo2,
} from "lucide-react";
import { api, errorMessage, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, fmtBytes, fmtRelative, fmtTime } from "@/lib/utils";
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

type MMS = Schemas["MMS"];
type MMSState = Schemas["MMSState"];
type MMSStatus = Schemas["MMSStatus"];
type Message = Schemas["MMSMessage"];
type Phone = Schemas["MMSPhone"];
type PhoneSettings = Schemas["PhoneSettings"];
type FrontEvent = Schemas["FrontEvent"];
type Site = Schemas["Site"];
type Tone = "ok" | "warn" | "err" | "neutral" | "info";

const sections = [
  { key: "overview", title: "Overview", icon: Gauge },
  { key: "messages", title: "Messages", icon: Inbox },
  { key: "phones", title: "Phones", icon: Smartphone },
  { key: "test", title: "Send a test MMS", icon: Send },
  { key: "settings", title: "Settings", icon: Settings2 },
  { key: "review", title: "Review", icon: FileDiff },
  { key: "deploy", title: "Deploy", icon: Play },
] as const;
type SectionKey = (typeof sections)[number]["key"];

/** validateMMSSearch: /mms?section=phones opens a section. */
export function validateMMSSearch(s: Record<string, unknown>): { section?: string } {
  return typeof s.section === "string" ? { section: s.section } : {};
}

/* ---------- message states ---------- */

const stateInfo: Record<Message["state"], { label: string; tone: Tone; hint: string }> = {
  queued: {
    label: "Waiting",
    tone: "info",
    hint: "Stored on the MMSC. The recipients were sent an SMS notification and have not fetched the message yet.",
  },
  delivering: { label: "Fetching", tone: "info", hint: "A phone fetched the message; waiting for its confirmation." },
  delivered: { label: "Delivered", tone: "ok", hint: "The phone fetched the message and confirmed it." },
  expired: { label: "Expired", tone: "err", hint: "Not fetched before its expiry; the MMSC dropped it." },
  rejected: { label: "Rejected", tone: "err", hint: "The phone declined the message, or the MMSC could not accept it." },
  forwarded: { label: "Forwarded", tone: "ok", hint: "Handed to another MMSC." },
  unreachable: { label: "Unreachable", tone: "err", hint: "The recipient could not be reached." },
};
const waitingStates = new Set<Message["state"]>(["queued", "delivering"]);

function StateBadge({ m }: { m: Message }) {
  const s = stateInfo[m.state] ?? { label: m.state, tone: "neutral" as Tone, hint: "" };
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

const number = (n: string) => (n && /^\d+$/.test(n) ? `+${n}` : n || "—");

const identityText: Record<MMS["identity"], { label: string; text: string }> = {
  token: {
    label: "Personal link (token)",
    text: "Each subscriber gets a personal MMSC URL with a secret token at its end. The MM1 front knows the sender by the token. Tokens are stored hashed: a link is shown once, when it is issued, and a new one replaces the old.",
  },
  static_ip: {
    label: "Fixed address",
    text: "Each subscriber's phone has a fixed address on the data network (set per phone below, matching the core's static IP for that subscriber). The MM1 front knows the sender by the address its request comes from. Everyone uses the same MMSC URL.",
  },
  trusted_header: {
    label: "Header from a trusted proxy",
    text: "A proxy or UPF in front of EasyIMS adds the sender's number in a header. The MM1 front believes that header only from the listed proxy addresses. Everyone uses the same MMSC URL.",
  },
};

/* ---------- Page ---------- */

export function MMSPage() {
  const can = useCan();
  const writable = can("config.write");
  const qc = useQueryClient();
  const search = useSearch({ strict: false }) as { section?: string };
  const linked = sections.find((s) => s.key === search.section && s.key !== "review" && s.key !== "deploy")?.key;
  const st = useQuery({ queryKey: ["mms"], queryFn: () => unwrap(api.GET("/mms")) });
  const status = useQuery({
    queryKey: ["mms-status"],
    queryFn: () => unwrap(api.GET("/mms/status")),
    refetchInterval: 10_000,
  });
  const [work, setWork] = useState<MMS>();
  const [base, setBase] = useState<string>();
  const [section, setSection] = useState<SectionKey>(linked ?? "overview");
  const [jobId, setJobId] = useState<number>();
  const [toReview, setToReview] = useState(false);

  const load = (c: MMS) => {
    const { $schema: _s, ...rest } = c as MMS & { $schema?: string };
    setWork(rest);
    setBase(canon(rest));
  };
  useEffect(() => {
    if (st.data && !work) load(st.data.mms);
  }, [st.data, work]);
  const dirty = useMemo(() => !!work && base !== undefined && canon(work) !== base, [work, base]);

  const save = useMutation({
    mutationFn: (c: MMS) => unwrap(api.PUT("/mms", { body: c })),
    onSuccess: (d) => {
      qc.setQueryData(["mms"], d);
      load(d.mms);
      void qc.invalidateQueries({ queryKey: ["ims-site"] });
    },
  });
  const deploy = useMutation({
    mutationFn: (overwrite: string[]) =>
      unwrap(api.POST("/mms/deploy", { params: { query: overwrite.length ? { overwrite } : {} } })),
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
  const state: MMSState = st.data;
  const set = (fn: (c: MMS) => void) =>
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
  const saved = state.mms;

  return (
    <Page>
      <PageHeader
        icon={<Images className="size-4.5" />}
        title="MMS"
        description="Picture and group messages. Phones post MMS over HTTP on their data APN to the MM1 front, which checks who sends and hands the message to the MMSC; the MMSC tells each recipient by an SMS notification (WAP Push over SMS over IMS), and the recipient's phone fetches the message. Settings are part of the IMS site; nothing is live until it is deployed."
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
        <Callout tone="warn" title="The saved MMS settings have problems" className="mb-4">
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
      {state.deployed && !state.applied && state.problems.length === 0 && (
        <Callout tone="info" title="The saved MMS settings are not deployed" className="mb-4">
          What runs is the deployed version. Review and deploy to apply the saved settings.
        </Callout>
      )}

      <div className="grid gap-5 lg:grid-cols-[220px_1fr]">
        <nav className="space-y-0.5" aria-label="MMS sections">
          {sections.map((s) => {
            const Icon = s.icon;
            const disabled =
              (s.key === "deploy" && !jobId) ||
              deploy.isPending ||
              (s.key === "review" && (save.isPending || !writable));
            const waiting = status.data?.mmsc ? waitingCount(status.data) : 0;
            return (
              <button
                key={s.key}
                type="button"
                disabled={disabled}
                onClick={() => (s.key === "review" ? void review() : setSection(s.key))}
                className={cn(
                  "flex w-full items-center gap-2.5 rounded-md px-3 py-2 text-left text-[13px] transition-colors disabled:opacity-40",
                  s.key === "settings" && "mt-3",
                  section === s.key ? "bg-surface-3 font-medium text-fg" : "text-fg-muted hover:bg-surface-2 hover:text-fg",
                )}
              >
                <Icon className="size-3.5" />
                <span className="flex-1">{s.title}</span>
                {s.key === "messages" && waiting > 0 && <span className="text-[11px] text-warn tabular-nums">{waiting}</span>}
                {s.key === "settings" && state.problems.length > 0 && <Dot tone="warn" />}
              </button>
            );
          })}
        </nav>

        <div className="min-w-0">
          {section === "overview" && (
            <OverviewSection state={state} status={status.data} fetching={status.isFetching} goto={setSection} />
          )}
          {["messages", "phones", "test"].includes(section) && !state.live && <NotRunning state={state} goto={setSection} />}
          {section === "messages" && state.live && <MessagesSection />}
          {section === "phones" && state.live && <PhonesSection state={state} />}
          {section === "test" && state.live && <TestSection />}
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
        Your MMS changes are not saved and will be lost.
      </Confirm>
    </Page>
  );
}

/** canon is a stable string of the settings, to tell whether they changed. */
function canon(c: MMS) {
  const o = c as Record<string, unknown>;
  return JSON.stringify(Object.keys(o).filter((k) => k !== "$schema").sort().map((k) => [k, o[k]]));
}

function waitingCount(s: MMSStatus) {
  const c = s.mmsc?.message_counts ?? {};
  return (c.queued ?? 0) + (c.delivering ?? 0);
}

function NotRunning({ state, goto }: { state: MMSState; goto: (s: SectionKey) => void }) {
  const why = !state.mms.enabled
    ? "MMS is turned off."
    : !state.deployed
      ? "The IMS has not been deployed yet."
      : "MMS is on in the saved settings but not in the deployed ones.";
  return (
    <Card>
      <Empty icon={<Images className="size-6" />} title="MMS is not running">
        {why} Deploy the saved settings to start it.{" "}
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

const resultTone: Record<FrontEvent["result"], Tone> = { accepted: "ok", forwarded: "info", refused: "warn", failed: "err" };

function OverviewSection({
  state,
  status,
  fetching,
  goto,
}: {
  state: MMSState;
  status?: MMSStatus;
  fetching: boolean;
  goto: (s: SectionKey) => void;
}) {
  const m = status?.mmsc;
  const counts = m?.message_counts ?? {};
  const f = status?.front;
  const link = status?.upstreams.find((u) => u.system_id === "mmsc") ?? status?.upstreams[0];
  const mmsc: { tone: Tone; value: string; detail?: string } = !state.mms.enabled
    ? { tone: "neutral", value: "Off", detail: "MMS is turned off" }
    : status?.running
      ? { tone: "ok", value: "Running", detail: m?.version ? `${m.version} · up ${m.uptime}` : undefined }
      : { tone: state.live ? "err" : "neutral", value: state.live ? "Not running" : "Not deployed", detail: status?.error };
  const waiting = (counts.queued ?? 0) + (counts.delivering ?? 0);
  const failed = (counts.expired ?? 0) + (counts.rejected ?? 0) + (counts.unreachable ?? 0);
  const rec = status?.reconcile;
  return (
    <div className="space-y-4">
      {!state.deployed && (
        <Callout tone="info" title="The IMS has not been deployed yet">
          MMS settings are deployed with the rest of the IMS site, from this page or from{" "}
          <Link to="/ims" className="text-accent hover:underline">
            IMS setup
          </Link>
          .
        </Callout>
      )}
      {state.mms.enabled && !state.sms_builtin && (
        <Callout tone="err" title="MMS needs the built-in SMSC">
          The MMSC tells recipients about a message by SMS over IMS, through the built-in SMSC. Turn SMS over IMS on with
          the built-in SMSC on the{" "}
          <Link to="/sms" search={{ section: "settings" }} className="text-accent hover:underline">
            SMS page
          </Link>
          .
        </Callout>
      )}
      {state.mms.enabled && state.ue_pools.length === 0 && (
        <Callout tone="warn" title="No UE pool is declared">
          EasyIMS routes MM1's replies to the phones through the core only for declared pools. Declare the pool of the{" "}
          <span className="mono">{state.mms.dnn}</span> APN under{" "}
          <Link to="/network" search={{ tab: "routes" }} className="text-accent hover:underline">
            Network → Routes → UE pool routing
          </Link>
          .
        </Callout>
      )}
      {state.mms.enabled && state.firewall_mode !== "off" && state.firewall_ue_pools.length === 0 && (
        <Callout tone="warn" title="MM1 is open to any address">
          The firewall's UE pools list is empty, so MM1's rule (like the P-CSCF's) admits every source. List the pools of
          the <span className="mono">{state.mms.dnn}</span> and IMS APNs under{" "}
          <Link to="/network" search={{ tab: "firewall" }} className="text-accent hover:underline">
            Network → Firewall → UE pools
          </Link>
          .
        </Callout>
      )}
      <Card>
        <CardHeader
          title="MMSC"
          description="Live state of the MMSC and its MM1 front, refreshed every 10 seconds."
          actions={fetching && <Spinner className="size-3.5" />}
        />
        <div className="grid grid-cols-2 lg:grid-cols-4">
          <Stat label="MMSC" tone={mmsc.tone} value={mmsc.value} detail={mmsc.detail} className="border-r" />
          <Stat
            className="lg:border-r"
            label="Waiting to be fetched"
            tone={m ? (waiting ? "warn" : "ok") : undefined}
            value={m ? waiting : "—"}
            detail={
              waiting ? (
                <button type="button" className="text-accent hover:underline" onClick={() => goto("messages")}>
                  see which
                </button>
              ) : (
                "messages"
              )
            }
          />
          <Stat
            className="border-t border-r lg:border-t-0"
            label="Delivered / failed"
            value={m ? `${(counts.delivered ?? 0) + (counts.forwarded ?? 0)} / ${failed}` : "—"}
            detail="failed: expired, rejected, unreachable"
          />
          <Stat
            className="border-t lg:border-t-0"
            label="Notifications (SMPP to the SMSC)"
            tone={link ? (link.state === "bound" ? "ok" : "err") : state.live ? "err" : undefined}
            value={link ? (link.state === "bound" ? "Connected" : link.state === "connecting" ? "Connecting" : "Down") : "—"}
            detail={link ? `${link.host}:${link.port} as ${link.system_id}` : "no SMPP link set yet"}
          />
        </div>
      </Card>
      <Card>
        <CardHeader
          title="MM1 front (easyims-mm1)"
          description={`What phones sent to ${state.address} since the front started${f ? ` (${fmtRelative(f.started)})` : ""}. Identity: ${identityText[state.mms.identity]?.label ?? state.mms.identity}.`}
        />
        {status?.front_error && state.live && (
          <Callout tone="err" title="The MM1 front is not answering" className="m-3">
            {status.front_error}
          </Callout>
        )}
        <div className="grid grid-cols-2 lg:grid-cols-4">
          <Stat className="border-r" label="Sent by phones" tone={f ? "ok" : undefined} value={f ? f.accepted : "—"} detail="accepted and handed to the MMSC" />
          <Stat
            className="lg:border-r"
            label="Refused"
            tone={f ? (f.refused ? "warn" : "ok") : undefined}
            value={f ? f.refused : "—"}
            detail="unknown sender, limits, bad requests"
          />
          <Stat
            className="border-t border-r lg:border-t-0"
            label="Failed"
            tone={f ? (f.failed ? "err" : "ok") : undefined}
            value={f ? f.failed : "—"}
            detail="the MMSC refused or did not answer"
          />
          <Stat className="border-t lg:border-t-0" label="Fetched" value={f ? f.retrievals : "—"} detail="messages phones downloaded" />
        </div>
        {f?.upstream_error && (
          <p className="border-t border-line px-4 py-2 text-[12.5px] text-err">
            Last error reaching the MMSC ({fmtRelative(f.upstream_error_at)}): {f.upstream_error}
          </p>
        )}
        <div className="border-t border-line px-4 py-2 text-[12.5px] text-fg-muted">
          Subscribers known to the front: <b className="text-fg tabular-nums">{rec?.phones ?? "—"}</b>
          {rec?.at && <> · checked {fmtRelative(rec.at)}</>}
          {rec?.error && <span className="text-warn"> · {rec.error}</span>}
          <span className="text-fg-subtle">
            {" "}
            (EasyIMS synchronises them from the HSS and checks the MMSC's link to the SMSC every minute.)
          </span>
        </div>
      </Card>
      {f && f.recent.length > 0 && (
        <Card>
          <CardHeader title="Recent requests" description="The newest requests phones made to MM1. Personal links are never shown." />
          <Table>
            <thead>
              <tr>
                <Th>Time</Th>
                <Th>From address</Th>
                <Th>Request</Th>
                <Th>Sender</Th>
                <Th>Result</Th>
                <Th className="hidden lg:table-cell">Size</Th>
              </tr>
            </thead>
            <tbody>
              {f.recent
                .slice()
                .reverse()
                .slice(0, 30)
                .map((e, i) => (
                  <tr key={`${e.time}-${i}`}>
                    <Td className="whitespace-nowrap" title={fmtTime(e.time)}>
                      {fmtRelative(e.time)}
                    </Td>
                    <Td className="mono">{e.remote}</Td>
                    <Td className="whitespace-nowrap">
                      <span className="mono">{e.method}</span> {e.type}
                      {e.recipients > 0 && <span className="text-fg-muted"> · {e.recipients} recipients</span>}
                    </Td>
                    <Td className="mono">
                      {e.sender ? number(e.sender) : "—"}
                      {e.identified_by && <span className="text-fg-subtle"> ({e.identified_by})</span>}
                    </Td>
                    <Td>
                      <Badge tone={resultTone[e.result] ?? "neutral"}>{e.result}</Badge>
                      {e.reason && <span className="ml-1.5 text-[12px] text-fg-muted">{e.reason}</span>}
                    </Td>
                    <Td className="hidden text-fg-muted lg:table-cell">{e.bytes ? fmtBytes(e.bytes) : "—"}</Td>
                  </tr>
                ))}
            </tbody>
          </Table>
        </Card>
      )}
      <Card>
        <CardHeader title="How MMS flows" description="What happens to a picture message, and where each step shows up." />
        <ol className="list-decimal space-y-1.5 py-3 pr-4 pl-9 text-[13px] text-fg/90">
          <li>
            The sender's phone posts the message (<span className="mono">m-send-req</span>) over HTTP on its data APN to
            the MMSC URL, which points at MM1 (<span className="mono">{state.address}</span>). The MM1 front works out who
            sends it, checks the recipients and the limits, and hands it to the MMSC; the phone shows it as sent.
          </li>
          <li>
            The MMSC stores the message and sends each recipient an SMS notification (a WAP Push to port 2948) through
            the built-in SMSC. The{" "}
            <Link to="/sms" search={{ section: "messages" }} className="text-accent hover:underline">
              SMS page
            </Link>{" "}
            lists these as "MMS notification".
          </li>
          <li>
            The recipient's phone fetches the message from the URL in the notification, on its own data APN, and
            confirms it: the message is <b>delivered</b>. A message nobody fetches expires after{" "}
            {state.mms.expiry_hours} hours.
          </li>
        </ol>
      </Card>
    </div>
  );
}

/* ---------- Messages ---------- */

function MessagesSection() {
  const [numberFilter, setNumberFilter] = useState("");
  const [stateFilter, setStateFilter] = useState<"" | "waiting" | "delivered" | "failed">("");
  const deferred = useDeferredValue(numberFilter.replace(/[^\d]/g, ""));
  const [open, setOpen] = useState<string>();
  const q = useQuery({
    queryKey: ["mms-messages", deferred, stateFilter],
    queryFn: () =>
      unwrap(
        api.GET("/mms/messages", {
          params: { query: { limit: 200, ...(deferred ? { number: deferred } : {}), ...(stateFilter ? { state: stateFilter } : {}) } },
        }),
      ),
    refetchInterval: 10_000,
  });
  const rows = q.data ?? [];
  return (
    <Card>
      <CardHeader
        title="Messages"
        description="The newest 200 messages, newest first. Subjects and content are hidden; opening a message shows its history and notifications."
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
              value={stateFilter}
              onChange={setStateFilter}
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
      {q.data && rows.length === 0 ? (
        <Empty icon={<Inbox className="size-6" />} title="No messages">
          {deferred || stateFilter ? "No message matches the filter." : "Messages appear here once phones send MMS."}
        </Empty>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Received</Th>
              <Th>From</Th>
              <Th>To</Th>
              <Th>State</Th>
              <Th className="hidden md:table-cell">Size</Th>
              <Th className="hidden lg:table-cell">Direction</Th>
            </tr>
          </thead>
          <tbody>
            {rows.map((m) => {
              const others = m.to.length - 1 + m.cc.length + m.bcc;
              return (
                <tr key={m.id} className="cursor-pointer hover:bg-surface-2" onClick={() => setOpen(m.id)}>
                  <Td className="whitespace-nowrap" title={fmtTime(m.received)}>
                    {fmtRelative(m.received)}
                  </Td>
                  <Td className="mono">{number(m.from)}</Td>
                  <Td className="mono">
                    {number(m.to[0] ?? "")}
                    {others > 0 && (
                      <Badge className="ml-1.5" title="A group message">
                        +{others}
                      </Badge>
                    )}
                  </Td>
                  <Td>
                    <StateBadge m={m} />
                  </Td>
                  <Td className="hidden text-fg-muted md:table-cell">{fmtBytes(m.size)}</Td>
                  <Td className="hidden text-fg-muted lg:table-cell">{m.direction === "mo" ? "from a phone" : "to phones"}</Td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      )}
      {open && <MessageDialog id={open} onClose={() => setOpen(undefined)} />}
    </Card>
  );
}

function MessageDialog({ id, onClose }: { id: string; onClose: () => void }) {
  const can = useCan();
  const manage = can("mms.manage");
  const qc = useQueryClient();
  const [confirmDelete, setConfirmDelete] = useState(false);
  const q = useQuery({
    queryKey: ["mms-message", id],
    queryFn: () => unwrap(api.GET("/mms/messages/{id}", { params: { path: { id } } })),
    refetchInterval: (qq) => (qq.state.data && !waitingStates.has(qq.state.data.message.state) ? false : 5000),
  });
  const reveal = useMutation({
    mutationFn: () => unwrap(api.POST("/mms/messages/{id}/reveal", { params: { path: { id } } })),
  });
  const refresh = () => {
    for (const k of ["mms-messages", "mms-message", "mms-status"]) void qc.invalidateQueries({ queryKey: [k] });
  };
  const requeue = useMutation({
    mutationFn: () => unwrap(api.POST("/mms/messages/{id}/requeue", { params: { path: { id } } })),
    onSuccess: () => {
      toast.success("The notification is sent again within a minute.");
      refresh();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  const del = useMutation({
    mutationFn: () => unwrap(api.DELETE("/mms/messages/{id}", { params: { path: { id } } })),
    onSuccess: () => {
      toast.success("Message deleted.");
      setConfirmDelete(false);
      refresh();
      onClose();
    },
  });
  const d = q.data;
  const m = d?.message;
  const waiting = !!m && waitingStates.has(m.state);
  const rows: [string, ReactNode][] = m
    ? [
        ["Message ID", <span className="mono">{m.id}</span>],
        ["Transaction ID", <span className="mono">{m.transaction_id}</span>],
        ["From", <span className="mono">{number(m.from)}</span>],
        ["To", <span className="mono">{m.to.map(number).join(", ") || "—"}</span>],
        ...(m.cc.length ? ([["Cc", <span className="mono">{m.cc.map(number).join(", ")}</span>]] as [string, ReactNode][]) : []),
        ...(m.bcc ? ([["Bcc", `${m.bcc} hidden ${m.bcc === 1 ? "recipient" : "recipients"}`]] as [string, ReactNode][]) : []),
        ["State", <StateBadge m={m} />],
        ["Received", fmtTime(m.received)],
        ["Last change", fmtTime(m.updated)],
        ...(waiting ? ([["Expires", fmtTime(m.expiry)]] as [string, ReactNode][]) : []),
        ["Size", fmtBytes(m.size)],
        ["Delivery report", m.delivery_report ? "asked for" : "not asked for"],
        ["Direction", m.direction === "mo" ? "sent by a phone (MO)" : "to phones (MT)"],
      ]
    : [];
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title="Picture message"
      wide
      footer={
        manage &&
        waiting && (
          <>
            <Button variant="outline" size="sm" onClick={() => setConfirmDelete(true)}>
              <Trash2 className="size-3.5" /> Delete
            </Button>
            <Button size="sm" variant="primary" loading={requeue.isPending} onClick={() => requeue.mutate()}>
              <RefreshCw className="size-3.5" /> Notify again
            </Button>
          </>
        )
      }
    >
      <ErrorBox error={q.error} />
      {!d && !q.error && <Spinner />}
      {d && (
        <>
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
          <div className="mt-4">
            <p className="text-[12.5px] font-medium">Notifications</p>
            {d.notifications.length === 0 ? (
              <p className="mt-1 text-[12.5px] text-fg-muted">No SMS notification was sent for this message.</p>
            ) : (
              <table className="mt-1 w-full text-[12.5px]">
                <thead>
                  <tr className="text-left text-fg-muted">
                    <th className="py-1 pr-2 font-normal">Recipient</th>
                    <th className="py-1 pr-2 font-normal">Part</th>
                    <th className="py-1 pr-2 font-normal">State</th>
                    <th className="py-1 pr-2 font-normal">SMSC message</th>
                    <th className="py-1 font-normal">Sent</th>
                  </tr>
                </thead>
                <tbody>
                  {d.notifications.map((n, i) => (
                    <tr key={`${n.recipient}-${n.segment}-${i}`} className="border-t border-line">
                      <td className="mono py-1 pr-2">{number(n.recipient)}</td>
                      <td className="py-1 pr-2 tabular-nums">
                        {n.segment + 1} of {n.segments}
                      </td>
                      <td className="py-1 pr-2">
                        <Badge tone={n.state === "delivered" ? "ok" : n.state === "failed" ? "err" : "info"}>{n.state}</Badge>
                        {n.error && <span className="ml-1 text-err">{n.error}</span>}
                      </td>
                      <td className="mono py-1 pr-2">
                        {n.smpp_id ? (
                          <Link
                            to="/sms"
                            search={{ section: "messages" }}
                            className="text-accent hover:underline"
                            title="The WAP Push SMS on the SMS page"
                          >
                            {n.smpp_id}
                          </Link>
                        ) : (
                          "—"
                        )}
                      </td>
                      <td className="py-1 whitespace-nowrap">{fmtTime(n.submitted)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          {d.events.length > 0 && (
            <div className="mt-4">
              <p className="text-[12.5px] font-medium">History</p>
              <ol className="mt-1 space-y-1 border-l border-line pl-3 text-[12.5px]">
                {d.events.map((e, i) => (
                  <li key={i}>
                    <span className="text-fg-muted">{fmtTime(e.time)}</span> · <span className="text-fg-subtle">{e.source}</span>{" "}
                    {e.summary}
                    {e.detail && <span className="mono block break-all text-fg-muted">{e.detail}</span>}
                  </li>
                ))}
              </ol>
            </div>
          )}
          <div className="mt-4 rounded-md border border-line bg-surface-2 p-3">
            {reveal.data ? (
              <>
                <p className="text-[12.5px] font-medium">Subject</p>
                <p className="mt-0.5 text-[13px] break-words">{reveal.data.subject || "(none)"}</p>
                <p className="mt-2 text-[12.5px] font-medium">Content</p>
                <div className="mt-1 space-y-2">
                  {reveal.data.parts.length === 0 && <p className="text-[13px] text-fg-muted">(no parts)</p>}
                  {reveal.data.parts.map((p, i) => (
                    <div key={i} className="rounded border border-line bg-surface p-2">
                      <p className="text-[11.5px] text-fg-muted">
                        <span className="mono">{p.content_type}</span>
                        {p.name && <> · {p.name}</>} · {fmtBytes(p.size)}
                      </p>
                      {p.data && /^image\//i.test(p.content_type) ? (
                        <img
                          src={`data:${p.content_type.split(";")[0].trim()};base64,${p.data}`}
                          alt={p.name || "picture"}
                          className="mt-1 max-h-72 max-w-full rounded"
                        />
                      ) : p.text !== undefined ? (
                        <p className="mt-1 text-[13px] whitespace-pre-wrap break-words">{p.text}</p>
                      ) : (
                        <p className="mt-1 text-[12px] text-fg-subtle">Not shown here.</p>
                      )}
                    </div>
                  ))}
                </div>
                <p className="mt-2 text-[11.5px] text-fg-subtle">This view was written to the audit log.</p>
              </>
            ) : can("mms.content") ? (
              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="text-[12.5px] text-fg-muted">
                  <ShieldAlert className="mr-1 inline size-3.5 align-[-2px]" />
                  The subject and content are hidden. Showing them is written to the audit log with your name.
                </p>
                <Button size="sm" variant="outline" loading={reveal.isPending} onClick={() => reveal.mutate()}>
                  <Eye className="size-3.5" /> Show content
                </Button>
              </div>
            ) : (
              <p className="text-[12.5px] text-fg-muted">
                The subject and content are hidden. Reading them needs the <span className="mono">mms.content</span>{" "}
                permission.
              </p>
            )}
            <ErrorBox error={reveal.error} className="mt-2" />
          </div>
        </>
      )}
      <Confirm
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title="Delete this message?"
        confirmLabel="Delete"
        danger
        loading={del.isPending}
        onConfirm={() => del.mutate()}
      >
        The message and its content are removed from the MMSC; recipients who have not fetched it get an error when they
        try. The deletion is written to the audit log.
        <ErrorBox error={del.error} className="mt-2" />
      </Confirm>
    </Dialog>
  );
}

/* ---------- Phones ---------- */

function PhonesSection({ state }: { state: MMSState }) {
  const [query, setQuery] = useState("");
  const deferred = useDeferredValue(query.replace(/[^\d]/g, ""));
  const [open, setOpen] = useState<Phone>();
  const q = useQuery({
    queryKey: ["mms-phones", deferred],
    queryFn: () => unwrap(api.GET("/mms/phones", { params: { query: deferred ? { query: deferred } : {} } })),
    refetchInterval: 30_000,
  });
  const rows = q.data ?? [];
  const mode = state.mms.identity;
  return (
    <Card>
      <CardHeader
        title="Phones"
        description={`Subscribers with an MSISDN, as the MM1 front knows them. ${identityText[mode]?.text ?? ""}`}
        actions={
          <>
            <Input
              placeholder="Number or IMSI"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              className="h-7 w-40 text-xs"
              aria-label="Filter phones"
            />
            {q.isFetching && <Spinner className="size-3.5" />}
          </>
        }
      />
      <ErrorBox error={q.error} className="m-3" />
      {q.data && rows.length === 0 ? (
        <Empty icon={<Smartphone className="size-6" />} title="No phones">
          {deferred
            ? "No subscriber matches the filter."
            : "Subscribers with an MSISDN appear here within a minute of MMS being deployed."}
        </Empty>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>MSISDN</Th>
              <Th className="hidden md:table-cell">IMSI</Th>
              <Th>{mode === "static_ip" ? "Fixed address" : "Personal link"}</Th>
              <Th className="hidden lg:table-cell">Last used</Th>
              <Th>Sent / refused</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {rows.map((p) => (
              <tr key={p.msisdn}>
                <Td className="mono">{number(p.msisdn)}</Td>
                <Td className="mono hidden md:table-cell">
                  {p.imsi ? (
                    <Link to="/subscribers/$imsi" params={{ imsi: p.imsi }} className="text-accent hover:underline">
                      {p.imsi}
                    </Link>
                  ) : (
                    "—"
                  )}
                </Td>
                <Td>
                  {mode === "static_ip" ? (
                    <span className="mono">{p.static_ip || "—"}</span>
                  ) : mode === "token" ? (
                    p.has_token ? (
                      <Tip content={`Issued ${fmtTime(p.token_set_at)}${p.token_set_by ? ` by ${p.token_set_by}` : ""}`}>
                        <span>
                          <Badge tone="ok">
                            <Link2 className="size-3" /> {p.token_hint ? `${p.token_hint}…` : "issued"}
                          </Badge>
                        </span>
                      </Tip>
                    ) : (
                      <Badge>none</Badge>
                    )
                  ) : (
                    <span className="text-fg-muted">from the proxy</span>
                  )}
                </Td>
                <Td className="hidden lg:table-cell" title={p.last_seen_agent}>
                  {p.last_seen_at ? (
                    <>
                      {fmtRelative(p.last_seen_at)}
                      {p.last_seen_ip && <span className="mono text-fg-muted"> · {p.last_seen_ip}</span>}
                    </>
                  ) : (
                    <span className="text-fg-muted">never</span>
                  )}
                </Td>
                <Td className="tabular-nums">
                  {p.sent} / <span className={p.refused ? "text-warn" : ""}>{p.refused}</span>
                </Td>
                <Td className="text-right">
                  <Button size="sm" variant="outline" onClick={() => setOpen(p)}>
                    <Smartphone className="size-3.5" /> Phone settings
                  </Button>
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      {open && <PhoneDialog phone={open} state={state} onClose={() => setOpen(undefined)} />}
    </Card>
  );
}

function qrDataURL(text: string) {
  const svg = renderSVG(text, { border: 2, pixelSize: 6 });
  return `data:image/svg+xml;utf8,${encodeURIComponent(svg)}`;
}

function CopyText({ text, label }: { text: string; label: string }) {
  const [done, setDone] = useState(false);
  return (
    <div className="relative">
      <pre className="mono overflow-x-auto rounded-md border border-line bg-bg p-2.5 pr-10 text-[12px] leading-relaxed whitespace-pre-wrap break-all">
        {text}
      </pre>
      <Button
        variant="ghost"
        size="icon"
        className="absolute top-1 right-1"
        title="Copy"
        aria-label={`Copy ${label}`}
        onClick={() => {
          void navigator.clipboard?.writeText(text);
          setDone(true);
          setTimeout(() => setDone(false), 1500);
        }}
      >
        {done ? <CheckCircle2 className="size-3.5 text-ok" /> : <Copy className="size-3.5" />}
      </Button>
    </div>
  );
}

function downloadProfile(ps: PhoneSettings) {
  if (!ps.mobileconfig) return;
  const url = URL.createObjectURL(new Blob([ps.mobileconfig], { type: "application/x-apple-aspen-config" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = `mms-${ps.msisdn}.mobileconfig`;
  a.click();
  URL.revokeObjectURL(url);
}

/** SettingsView shows a phone's MMS settings: the URL, a QR code, Android values and the iPhone profile. */
function SettingsView({ ps, fresh }: { ps: PhoneSettings; fresh?: boolean }) {
  const android: [string, string][] = [
    ["APN", ps.apn],
    ["APN type", ps.apn_type],
    ["MMSC", ps.mmsc_url],
    ["MMS proxy", ps.mms_proxy || "(blank)"],
    ["MMS port", ps.mms_port || "(blank)"],
    ["MCC / MNC", `${ps.mcc} / ${ps.mnc}`],
  ];
  return (
    <div className="space-y-3">
      {fresh && (
        <Callout tone="warn" title="Shown this once">
          EasyIMS keeps only a hash of the token. Copy the URL, scan the QR code or download the iPhone profile now; to
          see it again, issue a new link.
        </Callout>
      )}
      <div>
        <p className="mb-1 text-[12.5px] font-medium">MMSC URL</p>
        <CopyText text={ps.mmsc_url} label="MMSC URL" />
        {!ps.url_complete && (
          <p className="mt-1 text-[12px] text-fg-muted">
            Each phone's URL ends with its own token, shown only when the link is issued.
          </p>
        )}
      </div>
      {ps.url_complete && (
        <div className="flex flex-wrap items-start gap-4">
          <img src={qrDataURL(ps.mmsc_url)} alt="QR code of the MMSC URL" className="size-36 rounded border border-line bg-white" />
          <div className="min-w-0 flex-1 text-[12.5px] text-fg-muted">
            <p>Scan the QR code on the phone to copy the URL into its APN settings.</p>
            {ps.mobileconfig && (
              <Button className="mt-2" size="sm" variant="outline" onClick={() => downloadProfile(ps)}>
                <Download className="size-3.5" /> Download iPhone profile
              </Button>
            )}
            <p className="mt-1.5 text-[11.5px] text-fg-subtle">
              The profile sets the {ps.apn} APN with the MMSC URL. Its MMS keys are not in Apple's published schema: if
              the iPhone ignores them, enter the values by hand under Settings → Cellular → Cellular Data Network.
            </p>
          </div>
        </div>
      )}
      <div>
        <p className="mb-1 text-[12.5px] font-medium">Android: the {ps.apn} APN entry</p>
        <table className="w-full text-[12.5px]">
          <tbody>
            {android.map(([k, v]) => (
              <tr key={k} className="border-b border-line last:border-b-0">
                <td className="w-32 py-1 pr-3 text-fg-muted">{k}</td>
                <td className="mono py-1 break-all">{v}</td>
              </tr>
            ))}
          </tbody>
        </table>
        <p className="mt-1 text-[12px] text-fg-muted">
          iPhone (Cellular Data Network → MMS): APN <span className="mono">{ps.apn}</span>, MMSC as above, MMS Proxy blank,
          MMS Max Message Size <span className="mono">{ps.max_message_bytes}</span>.
        </p>
      </div>
    </div>
  );
}

function PhoneDialog({ phone, state, onClose }: { phone: Phone; state: MMSState; onClose: () => void }) {
  const can = useCan();
  const manage = can("mms.manage");
  const qc = useQueryClient();
  const mode = state.mms.identity;
  const [issued, setIssued] = useState<PhoneSettings>();
  const [confirmIssue, setConfirmIssue] = useState(false);
  const [confirmRevoke, setConfirmRevoke] = useState(false);
  const [ip, setIP] = useState(phone.static_ip ?? "");
  const settings = useQuery({
    queryKey: ["mms-phone-settings", phone.msisdn],
    queryFn: () => unwrap(api.GET("/mms/phones/{msisdn}/settings", { params: { path: { msisdn: phone.msisdn } } })),
  });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["mms-phones"] });
  const issue = useMutation({
    mutationFn: () => unwrap(api.POST("/mms/phones/{msisdn}/token", { params: { path: { msisdn: phone.msisdn } } })),
    onSuccess: (d) => {
      setIssued(d);
      setConfirmIssue(false);
      refresh();
    },
  });
  const revoke = useMutation({
    mutationFn: () => unwrap(api.DELETE("/mms/phones/{msisdn}/token", { params: { path: { msisdn: phone.msisdn } } })),
    onSuccess: () => {
      toast.success("Link revoked: the phone can't send MMS until a new link is issued.");
      setConfirmRevoke(false);
      setIssued(undefined);
      refresh();
    },
  });
  const staticIP = useMutation({
    mutationFn: () =>
      unwrap(api.PUT("/mms/phones/{msisdn}/static-ip", { params: { path: { msisdn: phone.msisdn } }, body: { ip: ip.trim() } })),
    onSuccess: () => {
      toast.success(ip.trim() ? "Fixed address saved." : "Fixed address cleared.");
      refresh();
    },
  });
  const ps = issued ?? settings.data;
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={`MMS settings for ${number(phone.msisdn)}`}
      description={identityText[mode]?.text}
      wide
      footer={
        manage &&
        mode === "token" && (
          <>
            {phone.has_token && !issued && (
              <Button variant="outline" size="sm" onClick={() => setConfirmRevoke(true)}>
                <Link2Off className="size-3.5" /> Revoke link
              </Button>
            )}
            <Button
              variant="primary"
              size="sm"
              loading={issue.isPending}
              onClick={() => (phone.has_token || issued ? setConfirmIssue(true) : issue.mutate())}
            >
              <Link2 className="size-3.5" /> {phone.has_token || issued ? "Issue a new link" : "Issue a link"}
            </Button>
          </>
        )
      }
    >
      <ErrorBox error={settings.error ?? issue.error} className="mb-3" />
      {mode === "token" && !issued && (
        <p className="mb-3 text-[12.5px] text-fg-muted">
          {phone.has_token
            ? `A link was issued ${fmtTime(phone.token_set_at)}${phone.token_set_by ? ` by ${phone.token_set_by}` : ""} (it starts ${phone.token_hint ?? "…"}). It can't be shown again.`
            : "No link has been issued: this phone can't send MMS yet (it can still receive)."}
          {!manage && " Issuing links needs the mms.manage permission."}
        </p>
      )}
      {mode === "static_ip" && (
        <div className="mb-4 flex flex-wrap items-end gap-2">
          <div className="min-w-56 flex-1">
            <Field label="Fixed address" hint="The phone's address on the data APN, as the core assigns it to this subscriber. Blank clears it.">
              <Input className="mono" value={ip} disabled={!manage} onChange={(e) => setIP(e.target.value)} placeholder="10.45.0.10" />
            </Field>
          </div>
          {manage && (
            <Button size="sm" variant="outline" loading={staticIP.isPending} onClick={() => staticIP.mutate()}>
              <Save className="size-3.5" /> Save
            </Button>
          )}
          <ErrorBox error={staticIP.error} className="w-full" />
        </div>
      )}
      {!ps && !settings.error && <Spinner />}
      {ps && <SettingsView ps={ps} fresh={!!issued} />}
      <Confirm
        open={confirmIssue}
        onOpenChange={setConfirmIssue}
        title="Issue a new link?"
        confirmLabel="Issue a new link"
        loading={issue.isPending}
        onConfirm={() => issue.mutate()}
      >
        The new link replaces the old one, which stops working at once: the phone can't send MMS until its settings
        carry the new URL. The change is written to the audit log (without the token).
      </Confirm>
      <Confirm
        open={confirmRevoke}
        onOpenChange={setConfirmRevoke}
        title="Revoke this phone's link?"
        confirmLabel="Revoke"
        danger
        loading={revoke.isPending}
        onConfirm={() => revoke.mutate()}
      >
        The phone can't send MMS until a new link is issued; it still receives them.
        <ErrorBox error={revoke.error} className="mt-2" />
      </Confirm>
    </Dialog>
  );
}

/* ---------- Test MMS ---------- */

function TestSection() {
  const can = useCan();
  const [to, setTo] = useState("");
  const [from, setFrom] = useState("");
  const [subject, setSubject] = useState("EasyIMS test");
  const [text, setText] = useState("EasyIMS test MMS");
  const [picture, setPicture] = useState(true);
  const [open, setOpen] = useState<string>();
  const recipients = to
    .split(/[\s,;]+/)
    .map((s) => s.trim())
    .filter(Boolean);
  const send = useMutation({
    mutationFn: () =>
      unwrap(api.POST("/mms/test", { body: { from: from.trim(), to: recipients, subject: subject.trim(), text, picture } })),
  });
  if (!can("mms.manage"))
    return (
      <Callout tone="info" title="Sending test messages needs the mms.manage permission">
        Operators and administrators have it.
      </Callout>
    );
  const r = send.data;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Send a test MMS"
          description="EasyIMS hands the message to the MMSC as a phone would. The MMSC stores it and notifies each recipient by SMS; the recipient's phone then fetches it over its data APN."
        />
        <form
          className="grid gap-4 p-4 sm:grid-cols-2"
          onSubmit={(e) => {
            e.preventDefault();
            send.mutate();
          }}
        >
          <Field label="To" hint="One or more subscribers' numbers, separated by commas or spaces. Two or more make a group message.">
            <Input className="mono" value={to} onChange={(e) => setTo(e.target.value)} placeholder="+15551230001, +15551230002" required />
          </Field>
          <Field label="From" hint="The sender number the recipients see. A subscriber's number lets the recipient reply.">
            <Input className="mono" value={from} onChange={(e) => setFrom(e.target.value)} placeholder="+15551230009" required />
          </Field>
          <Field label="Subject">
            <Input value={subject} maxLength={80} onChange={(e) => setSubject(e.target.value)} />
          </Field>
          <div className="flex items-end gap-2 pb-1.5">
            <Switch checked={picture} onCheckedChange={setPicture} label="Attach a test picture" />
            <span className="text-[13px]">Attach a small test picture (PNG)</span>
          </div>
          <div className="sm:col-span-2">
            <Field label="Text">
              <Textarea rows={3} value={text} maxLength={1000} onChange={(e) => setText(e.target.value)} />
            </Field>
          </div>
          <div className="flex items-center gap-3 sm:col-span-2">
            <Button
              type="submit"
              variant="primary"
              loading={send.isPending}
              disabled={!recipients.length || !from.trim() || (!text.trim() && !picture)}
            >
              <Send className="size-3.5" /> Send
            </Button>
            <p className="text-[12px] text-fg-subtle">Every test message is written to the audit log (without its content).</p>
          </div>
        </form>
        <ErrorBox error={send.error} className="mx-4 mb-4" />
      </Card>
      {r && (
        <Card>
          <CardHeader title="Result" />
          <div className="space-y-2 p-4 text-[13px]">
            <div className="flex flex-wrap items-center gap-2">
              <Badge tone={r.status === 128 ? "ok" : "err"}>
                <Dot tone={r.status === 128 ? "ok" : "err"} /> {r.status_name}
              </Badge>
              <span className="mono text-fg-muted">to {r.recipients.map(number).join(", ")}</span>
            </div>
            {r.status_text && <p className="text-fg-muted">{r.status_text}</p>}
            {r.status === 128 ? (
              <p>
                The MMSC accepted the message and notifies {r.recipients.length === 1 ? "the recipient" : "each recipient"} by
                SMS.{" "}
                {r.message_id && (
                  <button type="button" className="text-accent hover:underline" onClick={() => setOpen(r.message_id)}>
                    Follow the message
                  </button>
                )}
              </p>
            ) : (
              <p className="text-fg-muted">The MMSC did not accept the message.</p>
            )}
          </div>
        </Card>
      )}
      {open && <MessageDialog id={open} onClose={() => setOpen(undefined)} />}
    </div>
  );
}

/* ---------- Settings ---------- */

const num = (v: string) => (v === "" ? 0 : Number(v));

function SettingsSection({ c, set, state }: { c: MMS; set: (fn: (c: MMS) => void) => void; state: MMSState }) {
  const [advanced, setAdvanced] = useState(false);
  const n = (label: string, key: keyof MMS, hint?: string) => (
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
          title="MMS"
          description="When on, EasyIMS runs the MMSC (VectorCore MMSC) and its MM1 front (easyims-mm1). Notifications go as SMS over IMS through the built-in SMSC, so SMS must run on the built-in SMSC."
          actions={<Switch checked={c.enabled} onCheckedChange={(v) => set((x) => void (x.enabled = v))} label="MMS" />}
        />
        {c.enabled && !state.sms_builtin && (
          <Callout tone="warn" title="SMS does not run on the built-in SMSC" className="m-3">
            Turn SMS over IMS on with the built-in SMSC on the{" "}
            <Link to="/sms" search={{ section: "settings" }} className="text-accent hover:underline">
              SMS page
            </Link>
            .
          </Callout>
        )}
        {c.enabled && (
          <div className="grid gap-4 p-4 sm:grid-cols-2">
            {state.live ? (
              <Field label="MM1 address">
                <div className="flex items-center gap-2 text-[13px]">
                  <span className="mono">{state.address}</span>
                  <Link to="/network" search={{ tab: "bindings" }} className="text-accent hover:underline">
                    change on Service addresses
                  </Link>
                </div>
              </Field>
            ) : (
              <>
                <Field label="MM1 address" hint="Where phones reach MM1. Blank uses the P-CSCF address. Once MMS is deployed, it changes on Service addresses.">
                  <Input className="mono" value={c.ip ?? ""} onChange={(e) => set((x) => void (x.ip = e.target.value.trim()))} placeholder="P-CSCF address" />
                </Field>
                {n("MM1 port", "port", "The HTTP port in the MMSC URL (default 8002).")}
              </>
            )}
            <Field label="The MMSC URL names" hint={`Now: ${state.url}`}>
              <Segmented
                value={c.url_host}
                onChange={(v) => set((x) => void (x.url_host = v))}
                options={[
                  { value: "ip", label: "The address" },
                  { value: "fqdn", label: `mms.${state.domain}` },
                ]}
              />
            </Field>
            <Field label="Data APN (DNN)" hint="The APN phones send MMS on: their usual internet APN. The packet-core requirements route its pool to MM1.">
              <Input className="mono" value={c.dnn} onChange={(e) => set((x) => void (x.dnn = e.target.value.trim()))} />
            </Field>
          </div>
        )}
        {c.enabled && c.url_host === "fqdn" && (
          <p className="px-4 pb-3 text-[12px] text-fg-muted">
            With the name, the data APN's DNS server must resolve <span className="mono">mms.{state.domain}</span> (it is in
            EasyIMS's DNS zone). The address works without DNS.
          </p>
        )}
      </Card>
      {c.enabled && (
        <>
          <Card>
            <CardHeader title="Who sends" description="Phones do not authenticate on MM1, so the front must learn the sender another way." />
            <div className="space-y-3 p-4">
              <Segmented
                value={c.identity}
                onChange={(v) => set((x) => void (x.identity = v))}
                options={(Object.keys(identityText) as MMS["identity"][]).map((k) => ({ value: k, label: identityText[k].label }))}
              />
              <p className="text-[12.5px] text-fg-muted">{identityText[c.identity]?.text}</p>
              {c.identity === "trusted_header" && (
                <div className="grid gap-4 sm:grid-cols-2">
                  <Field label="Trusted proxies" hint="Addresses or prefixes of the proxies or UPFs that set the header, separated by commas.">
                    <Input
                      className="mono"
                      value={c.trusted_proxies.join(", ")}
                      onChange={(e) =>
                        set(
                          (x) =>
                            void (x.trusted_proxies = e.target.value
                              .split(/[\s,]+/)
                              .map((s) => s.trim())
                              .filter(Boolean)),
                        )
                      }
                      placeholder="192.0.2.10, 198.51.100.0/28"
                    />
                  </Field>
                  <Field label="Header" hint="The header carrying the sender's number.">
                    <Input className="mono" value={c.trusted_header} onChange={(e) => set((x) => void (x.trusted_header = e.target.value.trim()))} />
                  </Field>
                </div>
              )}
              <p className="text-[12px] text-fg-subtle">
                Whatever the mode, the front removes sender headers the phone sent, refuses a message whose sender it can't
                identify, and accepts only subscribers' numbers as recipients.
              </p>
            </div>
          </Card>
          <Card>
            <CardHeader title="Limits and retention" />
            <div className="grid gap-4 p-4 sm:grid-cols-3">
              {n("Largest message (KB)", "max_message_kb", "16–10240. Phones are told this size too.")}
              {n("Messages per hour per sender", "messages_per_hour", "1–10000.")}
              {n("Recipients per message", "max_recipients", "1–100.")}
              {n("Expiry (hours)", "expiry_hours", "How long a message waits to be fetched when the phone set no expiry (1–720).")}
              {n("Delete after (hours)", "retention_hours", "Messages are deleted after this, whatever their expiry (1–720, at least the expiry).")}
              <Field label="Delivery reports" hint="Reports to the sender that a message was fetched.">
                <Select value={c.delivery_reports} onChange={(e) => set((x) => void (x.delivery_reports = e.target.value as MMS["delivery_reports"]))}>
                  <option value="requested_only">When the phone asks</option>
                  <option value="always_on_failure">When asked, and on every failure</option>
                  <option value="disabled">Never</option>
                </Select>
              </Field>
            </div>
          </Card>
          <Card>
            <CardHeader title="Backups and logs" />
            <div className="space-y-4 p-4">
              <label className="flex items-start gap-3">
                <Switch checked={c.backup_content} onCheckedChange={(v) => set((x) => void (x.backup_content = v))} label="Back up message content" />
                <span className="text-[13px]">
                  Include stored messages in full backups
                  <span className="block text-[12px] text-fg-muted">
                    Off by default: the content is subscribers' pictures and videos, and it can be large. Without it, a
                    restored MMSC keeps its message list, but messages still waiting can't be fetched.
                  </span>
                </span>
              </label>
              <div className="max-w-xs">
                <Field label="Log level">
                  <Select value={c.log_level} onChange={(e) => set((x) => void (x.log_level = e.target.value as MMS["log_level"]))}>
                    {["debug", "info", "warn", "error"].map((v) => (
                      <option key={v}>{v}</option>
                    ))}
                  </Select>
                </Field>
              </div>
            </div>
          </Card>
          <Card>
            <CardHeader
              title="Local ports"
              description="All on 127.0.0.1: only MM1 above is reachable from the network."
              actions={
                <Button variant="ghost" size="sm" type="button" onClick={() => setAdvanced((v) => !v)}>
                  {advanced ? "Hide" : "Show"}
                </Button>
              }
            />
            {advanced && (
              <div className="grid gap-4 p-4 sm:grid-cols-3">
                {n("MMSC's own MM1", "internal_port", "Behind easyims-mm1.")}
                {n("MMSC API and metrics", "api_port", "EasyIMS and Prometheus read the MMSC here; no authentication.")}
                {n("easyims-mm1 status", "control_port", "Status and metrics of the front.")}
                {n("MM3 (e-mail)", "mm3_port", "Not used yet.")}
                {n("MM4 (other MMSCs)", "mm4_port", "Not used yet.")}
                {n("MM7 (applications)", "mm7_port", "Not used yet.")}
              </div>
            )}
          </Card>
          <Callout tone="info" title="Every setting of the MMSC">
            These settings are rendered into <span className="mono">/etc/vectorcore-mmsc/mmsc.yaml</span> and{" "}
            <span className="mono">/etc/easyims-mm1/mm1.yaml</span>. To see the files, or edit them in Advanced mode, open{" "}
            <Link to="/config/$component" params={{ component: "mms" }} className="text-accent hover:underline">
              <FileCog className="mr-0.5 inline size-3.5 align-[-2px]" />
              Configuration → MMSC
            </Link>{" "}
            and{" "}
            <Link to="/config/$component" params={{ component: "mm1" }} className="text-accent hover:underline">
              MM1 front
            </Link>
            . What the packet core must do is on the{" "}
            <Link to="/packet-core" className="text-accent hover:underline">
              Packet core
            </Link>{" "}
            page.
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
        The MMS settings are part of the IMS site. A change to MMS alone restarts the MMSC and its MM1 front and leaves
        the IMS running; turning MMS on also opens MM1 in the firewall and adds <span className="mono">mms.</span> to the
        DNS zone.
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
        confirmTitle="Deploy the MMS settings?"
        confirmLead="Writes the files above."
        confirmNote="A restart of the MMSC keeps stored messages; phones retry what they were sending."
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
    for (const k of ["mms", "mms-status", "ims-site"]) void qc.invalidateQueries({ queryKey: [k] });
  }, [done, qc]);
  return <DeployStep jobId={jobId} onBack={onBack} successText="Deployed: MMS runs with the new settings." />;
}
