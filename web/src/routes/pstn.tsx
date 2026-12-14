import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useBlocker, useSearch } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  ChevronRight,
  ExternalLink,
  Eye,
  FileDiff,
  Gauge,
  Grid3x3,
  Hash,
  ListOrdered,
  KeyRound,
  Pencil,
  PhoneOutgoing,
  Network,
  Play,
  Plus,
  Route as RouteIcon,
  Save,
  Server,
  Settings2,
  Siren,
  Trash2,
  Undo2,
  WandSparkles,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, fmtDuration } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Dot,
  Empty,
  ErrorBox,
  PageHeader,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
  Tip,
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";
import { DeployStep, ReviewStep } from "@/components/config/SiteDeploy";
import { useJob } from "@/components/config/JobProgress";
import {
  canon,
  fromServer,
  IconButton,
  problemArea,
  TestNumber,
  toBody,
  type AddressOption,
  type Area,
  type Carrier,
  type PSTN,
  type PSTNState,
  type SetPSTN,
  type Tone,
} from "@/components/pstn/common";
import { CarrierDialog, newCarrier } from "@/components/pstn/carrier";
import {
  EmergencySection,
  GatewaySection,
  NumbersSection,
  RoutesSection,
  ShortCodesSection,
} from "@/components/pstn/sections";
import { SetupWizard } from "@/components/pstn/wizard";
import { PBXSection, RulesSection } from "@/components/pstn/rules";

type PSTNStatus = Schemas["PSTNStatus"];
type CarrierStatus = Schemas["CarrierStatus"];
type Site = Schemas["Site"];

const sections = [
  { key: "overview", title: "Overview", icon: Gauge },
  { key: "carriers", title: "Carriers", icon: Server },
  { key: "routes", title: "Routes", icon: RouteIcon },
  { key: "rules", title: "Rules", icon: ListOrdered },
  { key: "pbx", title: "PBX", icon: Network },
  { key: "numbers", title: "Numbers", icon: Hash },
  { key: "short-codes", title: "Short codes", icon: Grid3x3 },
  { key: "emergency", title: "Emergency", icon: Siren },
  { key: "gateway", title: "Gateway", icon: Settings2 },
  { key: "review", title: "Review", icon: FileDiff },
  { key: "deploy", title: "Deploy", icon: Play },
] as const;
type SectionKey = (typeof sections)[number]["key"];

const areaSection: Record<Area, SectionKey> = {
  gateway: "gateway",
  carriers: "carriers",
  routes: "routes",
  rules: "rules",
  pbx: "pbx",
  numbering: "numbers",
  dids: "numbers",
  "short-codes": "short-codes",
  emergency: "emergency",
};
const problemSection = (p: string) => areaSection[problemArea(p)];

const PSTN_DASHBOARD = "easyims-pstn";

/** validatePSTNSearch: /pstn?section=numbers opens a section (the subscriber page links there). */
export function validatePSTNSearch(s: Record<string, unknown>): {
  section?: string;
} {
  return typeof s.section === "string" ? { section: s.section } : {};
}

/* ---------- Page ---------- */

export function PSTNPage() {
  const can = useCan();
  const writable = can("config.write");
  const qc = useQueryClient();
  const search = useSearch({ strict: false }) as { section?: string };
  const linked = sections.find(
    (s) => s.key === search.section && s.key !== "review" && s.key !== "deploy",
  )?.key;
  const st = useQuery({
    queryKey: ["pstn"],
    queryFn: () => unwrap(api.GET("/pstn")),
  });
  const status = useQuery({
    queryKey: ["pstn-status"],
    queryFn: () => unwrap(api.GET("/pstn/status")),
    refetchInterval: 10_000,
  });
  const [work, setWork] = useState<PSTN>();
  const [base, setBase] = useState<string>();
  const [section, setSection] = useState<SectionKey>(linked ?? "overview");
  const [wizard, setWizard] = useState(false);
  // Discarding restarts the wizard, whose carrier step keeps its own copy.
  const [wizardKey, setWizardKey] = useState(0);
  const [jobId, setJobId] = useState<number>();
  const [toReview, setToReview] = useState(false);

  const load = (p: PSTN) => {
    const w = fromServer(p);
    setWork(w);
    setBase(canon(w));
  };
  useEffect(() => {
    if (st.data && !work) {
      load(st.data.pstn);
      // Nothing set up yet: start with the wizard rather than the raw sections.
      if (writable && st.data.pstn.carriers.length === 0 && !linked)
        setWizard(true);
    }
  }, [st.data, work, writable, linked]);

  const dirty = useMemo(
    () => !!work && base !== undefined && canon(work) !== base,
    [work, base],
  );

  const save = useMutation({
    mutationFn: (p: PSTN) => unwrap(api.PUT("/pstn", { body: toBody(p) })),
    onSuccess: (d) => {
      qc.setQueryData(["pstn"], d);
      load(d.pstn);
      void qc.invalidateQueries({ queryKey: ["ims-site"] });
      void qc.invalidateQueries({ queryKey: ["pstn-status"] });
    },
  });
  const deploy = useMutation({
    mutationFn: (overwrite: string[]) =>
      unwrap(
        api.POST("/pstn/deploy", {
          params: { query: overwrite.length ? { overwrite } : {} },
        }),
      ),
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

  const state: PSTNState = st.data;
  const set: SetPSTN = (fn) =>
    setWork((cur) => {
      const next = structuredClone(cur!);
      fn(next);
      return next;
    });

  /** saveNow saves unsaved changes; false when saving failed (the ErrorBox shows why). */
  const saveNow = async () => {
    if (!dirty || !writable) return true;
    try {
      await save.mutateAsync(work);
      return true;
    } catch {
      return false;
    }
  };
  /** review saves first: deployment uses the saved site. */
  const review = async () => {
    setToReview(true);
    const ok = await saveNow();
    setToReview(false);
    if (!ok) return;
    setWizard(false);
    setSection("review");
  };

  const problems = state.problems;
  const problemSections = new Set(problems.map(problemSection));
  const counts: Partial<Record<SectionKey, number>> = {
    carriers: work.carriers.length,
    routes: work.routes.length,
    rules: (work.rules ?? []).length,
    pbx: work.carriers.filter((c) => c.role === "pbx").length,
    numbers: work.dids.length,
    "short-codes": work.short_codes.length,
  };
  const editing = section !== "review" && section !== "deploy";

  return (
    <Page>
      <PageHeader
        icon={<PhoneOutgoing className="size-4.5" />}
        title="PSTN Breakout"
        description="Calls between subscribers and the telephone network through SIP trunk carriers, handled by the Asterisk PSTN gateway, which also answers the test short codes. Changes are saved to the IMS site draft; nothing is live until it is deployed."
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {state.deployed ? (
              <Badge tone="ok">deployed</Badge>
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
            {writable && !wizard && (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setWizard(true)}
                disabled={deploy.isPending}
              >
                <WandSparkles className="size-3.5" /> Run setup wizard
              </Button>
            )}
            {writable && dirty && (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => {
                  load(state.pstn);
                  setWizardKey((k) => k + 1);
                }}
                disabled={save.isPending}
              >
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
                  save.mutate(work, {
                    onSuccess: () =>
                      toast.success("Saved. Deploy to make the changes live."),
                  })
                }
              >
                <Save className="size-3.5" /> Save
              </Button>
            )}
            {writable && !wizard && (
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

      {wizard ? (
        <SetupWizard
          key={wizardKey}
          p={work}
          set={set}
          state={state}
          dirty={dirty}
          saving={save.isPending}
          onSave={saveNow}
          onReview={() => void review()}
          onExit={() => setWizard(false)}
        />
      ) : (
        <>
          {problems.length > 0 && (
            <Callout
              tone="warn"
              title={`The saved settings have ${problems.length === 1 ? "a problem" : `${problems.length} problems`}`}
              className="mb-4"
            >
              <ul className="list-disc space-y-0.5 pl-5">
                {problems.map((p) => (
                  <li key={p}>
                    <button
                      type="button"
                      className="text-left hover:underline"
                      onClick={() => setSection(problemSection(p))}
                    >
                      {p}
                    </button>
                  </li>
                ))}
              </ul>
              <p className="mt-1.5 text-xs text-fg-muted">
                Deployment refuses settings with problems.
                {dirty &&
                  " These are the saved settings: save to check your changes."}
              </p>
            </Callout>
          )}

          <div className="grid gap-5 lg:grid-cols-[220px_1fr]">
            <nav className="space-y-0.5" aria-label="PSTN sections">
              {sections.map((s) => {
                const Icon = s.icon;
                const disabled =
                  (s.key === "deploy" && !jobId) ||
                  deploy.isPending ||
                  (s.key === "review" && save.isPending);
                return (
                  <button
                    key={s.key}
                    type="button"
                    disabled={disabled}
                    onClick={() =>
                      s.key === "review" ? void review() : setSection(s.key)
                    }
                    className={cn(
                      "flex w-full items-center gap-2.5 rounded-md px-3 py-2 text-left text-[13px] transition-colors disabled:opacity-40",
                      s.key === "review" && "mt-3",
                      section === s.key
                        ? "bg-surface-3 font-medium text-fg"
                        : "text-fg-muted hover:bg-surface-2 hover:text-fg",
                    )}
                  >
                    <Icon className="size-3.5" />
                    <span className="flex-1">{s.title}</span>
                    {problemSections.has(s.key) && (
                      <Tip content="Has problems">
                        <span>
                          <Dot tone="warn" />
                        </span>
                      </Tip>
                    )}
                    {counts[s.key] !== undefined && (
                      <span className="text-[11px] text-fg-subtle tabular-nums">
                        {counts[s.key]}
                      </span>
                    )}
                  </button>
                );
              })}
            </nav>

            <div className="min-w-0">
              {section === "overview" && (
                <OverviewSection
                  state={state}
                  p={work}
                  status={status.data}
                  statusError={status.error}
                  fetching={status.isFetching}
                  dirty={dirty}
                  goto={setSection}
                  onWizard={writable ? () => setWizard(true) : undefined}
                />
              )}
              {editing && section !== "overview" && (
                <fieldset disabled={!writable} className="min-w-0 space-y-4">
                  {section === "carriers" && (
                    <CarriersSection
                      p={work}
                      set={set}
                      addresses={state.addresses}
                      status={status.data}
                      readOnly={!writable}
                    />
                  )}
                  {section === "routes" && <RoutesSection p={work} set={set} />}
                  {section === "rules" && <RulesSection p={work} set={set} />}
                  {section === "pbx" && <PBXSection p={work} set={set} />}
                  {section === "numbers" && (
                    <NumbersSection p={work} set={set} />
                  )}
                  {section === "short-codes" && (
                    <ShortCodesSection
                      p={work}
                      set={set}
                      actions={state.actions}
                    />
                  )}
                  {section === "emergency" && (
                    <EmergencySection p={work} set={set} />
                  )}
                  {section === "gateway" && (
                    <GatewaySection p={work} set={set} />
                  )}
                </fieldset>
              )}
              {(section === "routes" ||
                section === "rules" ||
                section === "pbx") && (
                <div className="mt-4">
                  <TestNumber dirty={dirty} />
                </div>
              )}
              {section === "review" && (
                <ReviewSection
                  writable={writable}
                  problems={problems}
                  deploying={deploy.isPending}
                  onDeploy={(overwrite) => deploy.mutate(overwrite)}
                  error={deploy.error}
                />
              )}
              {section === "deploy" && (
                <DeploySection jobId={jobId} onBack={() => void review()} />
              )}
            </div>
          </div>
        </>
      )}

      <Confirm
        open={blocker.status === "blocked"}
        onOpenChange={(v) => !v && blocker.reset?.()}
        title="Leave without saving?"
        confirmLabel="Discard changes"
        danger
        onConfirm={() => blocker.proceed?.()}
      >
        Your PSTN changes are not saved and will be lost.
      </Confirm>
    </Page>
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
  tone?: "ok" | "warn" | "err" | "neutral";
  value: ReactNode;
  detail?: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("min-w-0 border-line px-4 py-3", className)}>
      <div className="text-[11.5px] text-fg-muted">{label}</div>
      <div className="mt-0.5 flex items-center gap-2">
        {tone && <Dot tone={tone} />}
        <span className="truncate text-[15px] font-semibold tabular-nums">
          {value}
        </span>
      </div>
      {detail && (
        <div className="mt-0.5 truncate text-[11.5px] text-fg-muted">
          {detail}
        </div>
      )}
    </div>
  );
}

const stateTone: Record<CarrierStatus["state"], Tone> = {
  ok: "ok",
  warn: "warn",
  down: "err",
  off: "neutral",
};
const stateLabel: Record<CarrierStatus["state"], string> = {
  ok: "OK",
  warn: "Check",
  down: "Down",
  off: "Off",
};

function regTone(r?: string): Tone {
  if (r === "Registered") return "ok";
  if (!r) return "neutral";
  if (r === "Rejected") return "err";
  return "warn";
}
const reachText: Record<string, { tone: Tone; label: string }> = {
  Avail: { tone: "ok", label: "reachable" },
  Unavail: { tone: "err", label: "not answering" },
  NonQual: { tone: "neutral", label: "keepalives off" },
  Unknown: { tone: "warn", label: "unknown" },
};

function GrafanaLink() {
  const can = useCan();
  const q = useQuery({
    queryKey: ["observability"],
    queryFn: () => unwrap(api.GET("/observability")),
    enabled: can("services.read"),
    staleTime: 60_000,
  });
  const board = q.data?.dashboards.find((b) => b.uid === PSTN_DASHBOARD);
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
  p,
  status,
  statusError,
  fetching,
  dirty,
  goto,
  onWizard,
}: {
  state: PSTNState;
  p: PSTN;
  status?: PSTNStatus;
  statusError: unknown;
  fetching: boolean;
  dirty: boolean;
  goto: (s: SectionKey) => void;
  onWizard?: () => void;
}) {
  const saved = state.pstn;
  const gw = !status
    ? { tone: "neutral" as const, value: "—", detail: undefined }
    : !status.enabled
      ? {
          tone: "neutral" as const,
          value: "Off",
          detail: "turned off in Gateway",
        }
      : status.running
        ? { tone: "ok" as const, value: "Running", detail: status.version }
        : {
            tone: "err" as const,
            value: "Not running",
            detail: status.error || "the gateway is not answering",
          };
  const maxOf = (id: string) =>
    p.carriers.find((c) => c.id === id)?.max_channels ?? 0;

  return (
    <div className="space-y-4">
      {!state.deployed && (
        <Callout tone="info" title="The IMS has not been deployed yet">
          Settings saved here are deployed with the rest of the IMS site, from
          this page or from{" "}
          <Link to="/ims" className="text-accent hover:underline">
            IMS setup
          </Link>
          .
        </Callout>
      )}
      {saved.enabled && saved.carriers.length === 0 && (
        <Callout tone="info" title="No carriers yet">
          Until a carrier is added, the gateway only answers the short codes and
          every other number outside the IMS is refused.{" "}
          {onWizard ? (
            <button
              type="button"
              className="text-accent hover:underline"
              onClick={onWizard}
            >
              Run the setup wizard
            </button>
          ) : (
            <button
              type="button"
              className="text-accent hover:underline"
              onClick={() => goto("carriers")}
            >
              See carriers
            </button>
          )}
        </Callout>
      )}
      {saved.enabled &&
        saved.carriers.length > 0 &&
        saved.routes.length === 0 && (
          <Callout tone="warn" title="No routes">
            Carriers are configured but no route sends numbers to them: every
            number outside the IMS is refused.{" "}
            <button
              type="button"
              className="text-accent hover:underline"
              onClick={() => goto("routes")}
            >
              Add a route
            </button>
          </Callout>
        )}

      <Card>
        <CardHeader
          title="Gateway"
          description="Live state of the PSTN gateway, refreshed every 10 seconds."
          actions={
            <>
              {fetching && <Spinner className="size-3.5" />}
              <GrafanaLink />
            </>
          }
        />
        {/* Borders per cell: divide-x leaves a stray edge and no row line in two columns. */}
        <div className="grid grid-cols-2 lg:grid-cols-4">
          <Stat
            label="PSTN gateway"
            tone={gw.tone}
            value={gw.value}
            detail={
              gw.detail && <span title={String(gw.detail)}>{gw.detail}</span>
            }
            className="border-r"
          />
          <Stat
            className="lg:border-r"
            label="Uptime"
            value={status?.running ? fmtDuration(status.uptime_seconds) : "—"}
          />
          <Stat
            className="border-t border-r lg:border-t-0"
            label="Calls now"
            value={status?.running ? status.calls : "—"}
            detail="active calls"
          />
          <Stat
            className="border-t lg:border-t-0"
            label="Channels now"
            value={status?.running ? status.channels : "—"}
            detail="IMS and carrier legs"
          />
        </div>
        {!!statusError && (
          <div className="border-t border-line p-3">
            <ErrorBox error={statusError} />
          </div>
        )}
      </Card>

      <Card>
        <CardHeader
          title="Carriers"
          description="Registration, keepalive reachability and calls of each trunk, as the gateway sees them."
          actions={
            <Button size="sm" variant="ghost" onClick={() => goto("carriers")}>
              Edit carriers <ChevronRight className="size-3.5" />
            </Button>
          }
        />
        {!status || status.carriers.length === 0 ? (
          <p className="px-4 py-4 text-[13px] text-fg-muted">
            {status ? "No carriers are configured." : "Loading…"}
          </p>
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Carrier</Th>
                <Th>Registration</Th>
                <Th>Reachability</Th>
                <Th className="text-right">Channels</Th>
                <Th>State</Th>
                <Th>Detail</Th>
              </tr>
            </thead>
            <tbody>
              {status.carriers.map((c) => {
                const reach = c.reachable ? reachText[c.reachable] : undefined;
                const max = maxOf(c.id);
                return (
                  <tr key={c.id}>
                    <Td>
                      <div className="font-medium">{c.name}</div>
                      <div className="mono text-[11.5px] text-fg-subtle">
                        {c.id}
                      </div>
                    </Td>
                    <Td>
                      {c.auth === "ip" ? (
                        <span className="text-[12.5px] text-fg-muted">
                          IP authentication
                        </span>
                      ) : (
                        <Badge tone={regTone(c.registration)}>
                          {c.registration || "none"}
                        </Badge>
                      )}
                    </Td>
                    <Td>
                      {reach ? (
                        <span className="flex items-center gap-1.5 text-[12.5px]">
                          <Dot tone={reach.tone} />
                          {reach.label}
                          {c.rtt_ms != null && c.reachable === "Avail" && (
                            <span className="text-fg-muted tabular-nums">
                              · {c.rtt_ms} ms
                            </span>
                          )}
                        </span>
                      ) : (
                        <span className="text-fg-subtle">
                          {c.reachable || "—"}
                        </span>
                      )}
                    </Td>
                    <Td className="text-right tabular-nums">
                      {c.channels}
                      {max > 0 && (
                        <span className="text-fg-subtle"> / {max}</span>
                      )}
                    </Td>
                    <Td>
                      <Badge tone={stateTone[c.state]}>
                        {stateLabel[c.state]}
                      </Badge>
                    </Td>
                    <Td className="text-[12.5px] text-fg-muted">{c.detail}</Td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
        )}
      </Card>

      <TestNumber dirty={dirty} />
    </div>
  );
}

/* ---------- Carriers ---------- */

function CarriersSection({
  p,
  set,
  addresses,
  status,
  readOnly,
}: {
  p: PSTN;
  set: SetPSTN;
  addresses: AddressOption[];
  status?: PSTNStatus;
  readOnly: boolean;
}) {
  const [editing, setEditing] = useState<{
    index: number | null;
    carrier: Carrier;
    key: number;
  } | null>(null);
  const [remove, setRemove] = useState<number | null>(null);
  const live = (id: string) => status?.carriers.find((c) => c.id === id);
  const removing = remove !== null ? p.carriers[remove] : undefined;
  const usedBy = removing
    ? p.routes.filter((r) => r.carriers.includes(removing.id))
    : [];

  return (
    <>
      <Card>
        <CardHeader
          title="Carriers"
          description="SIP trunks to telephone carriers. A registration trunk signs in with a username and password; an IP trunk is recognised by the gateway's address. Calls from a carrier are accepted only from its hosts and extra source addresses."
          actions={
            !readOnly && (
              <Button
                size="sm"
                onClick={() =>
                  setEditing({
                    index: null,
                    carrier: newCarrier(addresses),
                    key: Date.now(),
                  })
                }
              >
                <Plus className="size-3.5" /> Add carrier
              </Button>
            )
          }
        />
        {p.carriers.length === 0 ? (
          <Empty icon={<Server className="size-6" />} title="No carriers yet">
            Without carriers the gateway only answers the short codes. Add the
            SIP trunk your carrier gave you, then a route that uses it.
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Carrier</Th>
                <Th>Sign-in</Th>
                <Th>Local address</Th>
                <Th>Hosts</Th>
                <Th>Codecs</Th>
                <Th>Live</Th>
                <Th>Enabled</Th>
                <Th className="w-24 text-right">Actions</Th>
              </tr>
            </thead>
            <tbody>
              {p.carriers.map((c, i) => {
                const l = live(c.id);
                return (
                  <tr key={c.id || i} className="hover:bg-surface-2/60">
                    <Td>
                      <div className="font-medium">{c.name || "—"}</div>
                      <div className="mono text-[11.5px] text-fg-subtle">
                        {c.id}
                      </div>
                    </Td>
                    <Td className="text-[12.5px]">
                      {c.auth === "registration" ? (
                        <span className="flex items-center gap-1.5">
                          Registration
                          {c.has_password || c.password ? (
                            <Tip content="A password is stored">
                              <KeyRound className="size-3.5 text-ok" />
                            </Tip>
                          ) : (
                            <Badge tone="err">no password</Badge>
                          )}
                        </span>
                      ) : (
                        "IP address"
                      )}
                    </Td>
                    <Td className="mono text-[12px]">
                      {c.transport.toUpperCase()} {c.bind_ip}:{c.bind_port}
                    </Td>
                    <Td className="mono max-w-56 truncate text-[12px]">
                      {c.hosts.join(", ") || "—"}
                    </Td>
                    <Td className="mono text-[12px]">{c.codecs.join(", ")}</Td>
                    <Td>
                      {l ? (
                        <Tip content={l.detail}>
                          <span className="inline-flex items-center gap-1.5 text-[12.5px]">
                            <Dot tone={stateTone[l.state]} />
                            {stateLabel[l.state]}
                          </span>
                        </Tip>
                      ) : (
                        <span className="text-[12.5px] text-fg-subtle">
                          not saved
                        </span>
                      )}
                    </Td>
                    <Td>
                      <Switch
                        checked={c.enabled}
                        label={`Enable ${c.name}`}
                        onCheckedChange={(v) =>
                          set((s) => void (s.carriers[i].enabled = v))
                        }
                      />
                    </Td>
                    <Td className="text-right">
                      {/* The fieldset disables these for read-only users; viewing stays possible. */}
                      <div className="inline-flex gap-0.5">
                        {readOnly ? (
                          <span
                            role="button"
                            tabIndex={0}
                            aria-label={`View ${c.name}`}
                            title="View"
                            className="inline-flex size-7 cursor-pointer items-center justify-center rounded-md text-fg-muted hover:bg-surface-3 hover:text-fg"
                            onClick={() =>
                              setEditing({
                                index: i,
                                carrier: structuredClone(c),
                                key: Date.now(),
                              })
                            }
                            onKeyDown={(e) =>
                              (e.key === "Enter" || e.key === " ") &&
                              setEditing({
                                index: i,
                                carrier: structuredClone(c),
                                key: Date.now(),
                              })
                            }
                          >
                            <Eye className="size-4" />
                          </span>
                        ) : (
                          <>
                            <IconButton
                              label={`Edit ${c.name}`}
                              onClick={() =>
                                setEditing({
                                  index: i,
                                  carrier: structuredClone(c),
                                  key: Date.now(),
                                })
                              }
                            >
                              <Pencil className="size-4" />
                            </IconButton>
                            <IconButton
                              label={`Delete ${c.name}`}
                              danger
                              onClick={() => setRemove(i)}
                            >
                              <Trash2 className="size-4" />
                            </IconButton>
                          </>
                        )}
                      </div>
                    </Td>
                  </tr>
                );
              })}
            </tbody>
          </Table>
        )}
      </Card>

      {editing && (
        <CarrierDialog
          key={editing.key}
          initial={editing.carrier}
          isNew={editing.index === null}
          otherIds={p.carriers
            .filter((_, i) => i !== editing.index)
            .map((c) => c.id)}
          addresses={addresses}
          numbering={p.numbering}
          readOnly={readOnly}
          onClose={() => setEditing(null)}
          onApply={(c) => {
            set((s) => {
              if (editing.index === null) s.carriers.push(c);
              else s.carriers[editing.index] = c;
            });
            setEditing(null);
          }}
        />
      )}
      <Confirm
        open={!!removing}
        onOpenChange={(v) => !v && setRemove(null)}
        title={`Delete carrier ${removing?.name ?? ""}?`}
        confirmLabel="Delete"
        danger
        onConfirm={() => {
          const id = removing?.id;
          set((s) => {
            s.carriers.splice(remove!, 1);
            for (const r of s.routes)
              r.carriers = r.carriers.filter((x) => x !== id);
          });
          setRemove(null);
        }}
      >
        <p>
          The trunk and its stored password are removed when you save and
          deploy.
        </p>
        {usedBy.length > 0 && (
          <p className="mt-2">
            It is also taken out of{" "}
            {usedBy.length === 1 ? "the route" : `${usedBy.length} routes`}{" "}
            {usedBy.map((r) => r.name).join(", ")}.
          </p>
        )}
      </Confirm>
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
  // Always the saved site, fetched fresh: deployment uses exactly that.
  const q = useQuery({
    queryKey: ["ims-site"],
    queryFn: () => unwrap(api.GET("/ims/site")),
    refetchOnMount: "always",
  });
  const site = useMemo<Site | undefined>(() => {
    if (!q.data) return undefined;
    const { $schema: _schema, ...rest } = q.data.site as Site & {
      $schema?: string;
    };
    return rest;
  }, [q.data]);

  if (q.error) return <ErrorBox error={q.error} />;
  if (!q.data || !site || !q.isFetchedAfterMount) {
    return (
      <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
        <Spinner /> Loading the saved site…
      </Card>
    );
  }
  const missing = q.data.prerequisites.filter((p) => !p.installed);
  return (
    <div className="space-y-4">
      <Callout tone="info" title="Deploys the saved IMS site">
        These PSTN settings are part of the IMS site. A change to the PSTN
        gateway alone reloads the gateway and leaves the IMS running; if other
        IMS settings in the saved draft changed too, the IMS services restart.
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
        confirmTitle="Deploy the PSTN settings?"
        confirmLead="Writes the files above."
      />
    </div>
  );
}

function DeploySection({
  jobId,
  onBack,
}: {
  jobId?: number;
  onBack: () => void;
}) {
  const qc = useQueryClient();
  const { data: job } = useJob(jobId);
  const done = !!job?.finished_at;
  useEffect(() => {
    if (!done) return;
    void qc.invalidateQueries({ queryKey: ["pstn"] });
    void qc.invalidateQueries({ queryKey: ["pstn-status"] });
    void qc.invalidateQueries({ queryKey: ["ims-site"] });
  }, [done, qc]);
  return (
    <DeployStep
      jobId={jobId}
      onBack={onBack}
      successText="Deployed: the PSTN gateway runs the new configuration."
    />
  );
}
