// Wi-Fi Calling (VoWiFi, ADR-0028): phones reach the IMS through the
// packet core's ePDG and register with the P-CSCF as on LTE. This page
// gathers everything about it: the live status, the IMS settings for
// phones on Wi-Fi (call QoS and the ePDG check, saved to the site draft
// and deployed), Wi-Fi calling on/off with the ePDG it is written for
// (the packet core profile), and the setup checklist for what lives
// outside EasyIMS.
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useBlocker, useSearch } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  AudioLines,
  BookOpen,
  FileDiff,
  Gauge,
  ListChecks,
  Play,
  RadioTower,
  Save,
  ScanSearch,
  Undo2,
  Wifi,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import { epdgAddressError, resolverError } from "@/lib/wifi";
import {
  checklist,
  epdgLabel,
  epdgOptions,
  profileBody,
  stepTitle,
  toggleAck,
  wifiBody,
  wifiSection,
  wifiSections,
  type ChecklistKey,
  type EPDGKind,
  type WiFiSection,
  type WiFiSettings,
} from "@/lib/wifipage";
import { Page } from "@/components/layout/AppShell";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Dot,
  ErrorBox,
  Field,
  Input,
  PageHeader,
  Select,
  Spinner,
  Switch,
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";
import { DeployStep, ReviewStep } from "@/components/config/SiteDeploy";
import { useJob } from "@/components/config/JobProgress";
import { WrongAPNPanel } from "@/components/wifi/access";
import {
  AccessCounts,
  AccessSources,
  AccessTable,
  EPDGCheck,
  EPDGDNS,
  PoolNote,
  epdgStatus,
  type WiFiHealth,
} from "@/components/wifi/status";
import {
  RequirementBody,
  ResultIcon,
  useCopied,
  type CoreCheck,
} from "@/components/packetcore/Requirement";
import { useHealth } from "@/routes/health";

type WiFiState = Schemas["WiFiState"];
type CoreState = Schemas["CoreState"];
type Site = Schemas["Site"];

const sectionIcon: Record<WiFiSection, typeof Gauge> = {
  overview: Gauge,
  core: RadioTower,
  qos: AudioLines,
  check: ScanSearch,
  checklist: ListChecks,
  review: FileDiff,
  deploy: Play,
};

const qosWord = (q: string | undefined) =>
  q === "cellular" ? "Same as cellular" : "Off";

const linkClass = "text-accent hover:underline";

/* ---------- Page ---------- */

export function WiFiPage() {
  const can = useCan();
  const writable = can("config.write");
  const qc = useQueryClient();
  const search = useSearch({ strict: false }) as { section?: string };
  const st = useQuery({
    queryKey: ["wifi"],
    queryFn: () => unwrap(api.GET("/wifi")),
  });
  const pc = useQuery({
    queryKey: ["packet-core"],
    queryFn: () => unwrap(api.GET("/packet-core")),
  });
  const health = useHealth(can("services.read"));
  const [work, setWork] = useState<WiFiSettings>();
  const [base, setBase] = useState<string>();
  const [section, setSection] = useState<WiFiSection>(
    wifiSection(search.section),
  );
  useEffect(() => {
    if (search.section) setSection(wifiSection(search.section));
  }, [search.section]);
  const [jobId, setJobId] = useState<number>();
  const [toReview, setToReview] = useState(false);

  const load = (w: Schemas["WiFi"]) => {
    const b = wifiBody(w);
    setWork(b);
    setBase(JSON.stringify(b));
  };
  useEffect(() => {
    if (st.data && !work) load(st.data.wifi);
  }, [st.data, work]);
  const dirty = useMemo(
    () => !!work && base !== undefined && JSON.stringify(work) !== base,
    [work, base],
  );

  const save = useMutation({
    mutationFn: (w: WiFiSettings) => unwrap(api.PUT("/wifi", { body: w })),
    onSuccess: (d) => {
      qc.setQueryData(["wifi"], d);
      load(d.wifi);
      void qc.invalidateQueries({ queryKey: ["ims-site"] });
      void qc.invalidateQueries({ queryKey: ["packet-core"] });
    },
  });
  const deploy = useMutation({
    mutationFn: (overwrite: string[]) =>
      unwrap(
        api.POST("/wifi/deploy", {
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
  const state: WiFiState = st.data;
  const core = pc.data;
  const set = (fn: (w: WiFiSettings) => void) =>
    setWork((cur) => {
      const n = structuredClone(cur!);
      fn(n);
      return n;
    });
  const review = async () => {
    setToReview(true);
    try {
      if (dirty && writable) await save.mutateAsync(work);
      setSection("review");
    } catch {
      /* the ErrorBox shows why */
    } finally {
      setToReview(false);
    }
  };
  const editing = section === "qos" || section === "check";
  const steps = core
    ? checklist(core.sheet, core.checks?.items, Object.keys(core.profile.acks ?? {}))
    : [];
  const checklistWarn =
    !!core?.profile.vowifi &&
    steps.some((s) => s.result === "fail" || s.result === "warn");
  const problemSection = (p: string): WiFiSection =>
    /QoS/i.test(p) ? "qos" : "check";

  return (
    <Page>
      <PageHeader
        icon={<Wifi className="size-4.5" />}
        title="Wi-Fi Calling"
        description="Phones call over Wi-Fi through an ePDG in your packet core, then register with this IMS as they do on LTE. EasyIMS never installs or configures the ePDG: here you set how the IMS treats those phones, follow the setup checklist for the core, the ePDG, the Wi-Fi network and the handsets, and see who is on Wi-Fi. Call QoS and the ePDG check are part of the IMS site; nothing is live until it is deployed."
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
            {core &&
              (core.profile.vowifi ? (
                <Badge
                  tone="accent"
                  title="Wi-Fi calling is on in the packet core profile (Core and ePDG)"
                >
                  on
                </Badge>
              ) : (
                <Badge title="Wi-Fi calling is off in the packet core profile (Core and ePDG)">
                  off
                </Badge>
              ))}
            {!writable && <Badge>read-only</Badge>}
            <HistoryButton kind="site" />
            {dirty && (
              <Badge tone="warn">
                <Dot tone="warn" /> unsaved changes
              </Badge>
            )}
            {writable && dirty && (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => load(state.wifi)}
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
        <Callout
          tone="warn"
          title="The saved Wi-Fi calling settings have problems"
          className="mb-4"
        >
          <ul className="list-disc space-y-0.5 pl-5">
            {state.problems.map((p) => (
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
        <nav className="space-y-0.5" aria-label="Wi-Fi Calling sections">
          {wifiSections.map((s) => {
            const Icon = sectionIcon[s.key];
            const disabled =
              (s.key === "deploy" && !jobId) ||
              deploy.isPending ||
              (s.key === "review" && (save.isPending || !writable));
            const warn =
              (s.key === "checklist" && checklistWarn) ||
              ((s.key === "qos" || s.key === "check") &&
                state.problems.some((p) => problemSection(p) === s.key));
            return (
              <button
                key={s.key}
                type="button"
                disabled={disabled}
                aria-current={section === s.key ? "page" : undefined}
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
                {warn && <Dot tone="warn" />}
              </button>
            );
          })}
        </nav>

        <div className="min-w-0">
          {section === "overview" && (
            <OverviewSection
              state={state}
              core={core}
              coreError={pc.error}
              health={health.data?.wifi}
              healthError={health.error}
              healthAllowed={can("services.read")}
              healthLoading={health.isPending}
              goto={setSection}
            />
          )}
          {section === "core" && (
            <CoreSection
              core={core}
              coreError={pc.error}
              writable={writable}
              qos={work.qos}
              goto={setSection}
            />
          )}
          {editing && (
            <fieldset disabled={!writable} className="min-w-0 space-y-4">
              {section === "qos" && (
                <QoSSection
                  w={work}
                  set={set}
                  state={state}
                  epdg={core?.profile.vowifi ? core.profile.epdg : undefined}
                />
              )}
              {section === "check" && (
                <CheckSection
                  w={work}
                  set={set}
                  state={state}
                  result={health.data?.wifi.epdg}
                />
              )}
            </fieldset>
          )}
          {section === "checklist" && (
            <ChecklistSection
              core={core}
              coreError={pc.error}
              health={health.data?.wifi}
              writable={writable}
              goto={setSection}
            />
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
          {section === "deploy" && (
            <DeploySection jobId={jobId} onBack={() => void review()} />
          )}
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
        Your Wi-Fi calling changes are not saved and will be lost.
      </Confirm>
    </Page>
  );
}

/* ---------- shared bits ---------- */

function Stat({
  label,
  value,
  hint,
  tone,
}: {
  label: string;
  value: ReactNode;
  hint?: ReactNode;
  tone?: "ok" | "warn" | "err" | "muted";
}) {
  return (
    <div className="bg-surface px-4 py-3">
      <div className="text-[11.5px] text-fg-muted">{label}</div>
      <div
        className={cn(
          "mt-0.5 text-[15px] font-semibold tabular-nums",
          tone === "ok" && "text-ok",
          tone === "warn" && "text-warn",
          tone === "err" && "text-err",
          tone === "muted" && "text-fg-subtle",
        )}
      >
        {value}
      </div>
      {hint && <div className="mt-0.5 text-[11.5px] text-fg-subtle">{hint}</div>}
    </div>
  );
}

function SectionLink({
  to,
  goto,
  children,
}: {
  to: WiFiSection;
  goto: (s: WiFiSection) => void;
  children: ReactNode;
}) {
  return (
    <button type="button" className={linkClass} onClick={() => goto(to)}>
      {children}
    </button>
  );
}

function DocsLink({ anchor, children }: { anchor?: string; children: ReactNode }) {
  return (
    <Link
      to="/docs/$section/$slug"
      params={{ section: "ims", slug: "wifi-calling" }}
      hash={anchor}
      className={linkClass}
    >
      {children}
    </Link>
  );
}

/** EmergencyNote: what an operator must tell users before offering Wi-Fi
 * calling (ADR-0020, 47 CFR 9.11). */
function EmergencyNote() {
  return (
    <Callout tone="neutral" title="Before offering Wi-Fi calling">
      <ul className="list-disc space-y-1 pl-4">
        <li>
          Emergency calls can&apos;t complete over Wi-Fi: EasyIMS refuses every
          emergency call (design record ADR-0020), so the phone has to place it
          over a mobile network instead.
        </li>
        <li>
          In the US, an operator that offers Wi-Fi calling with PSTN service
          (calls to and from ordinary phone numbers) must collect a Registered
          Location for each line (47 CFR 9.11).
        </li>
      </ul>
    </Callout>
  );
}

/* ---------- Overview ---------- */

function OverviewSection({
  state,
  core,
  coreError,
  health,
  healthError,
  healthAllowed,
  healthLoading,
  goto,
}: {
  state: WiFiState;
  core?: CoreState;
  coreError: unknown;
  health?: WiFiHealth;
  healthError: unknown;
  healthAllowed: boolean;
  healthLoading: boolean;
  goto: (s: WiFiSection) => void;
}) {
  const a = health?.access;
  const wifiUEs = a?.ues.filter((u) => u.access === "wifi") ?? [];
  const refused = a?.wrong_apn ?? [];
  const probe = health?.epdg;
  const liveQoS = state.live?.qos ?? state.wifi.qos;
  const liveProbe = state.live?.epdg_probe.enabled ?? false;
  return (
    <div className="space-y-4">
      <ErrorBox error={coreError} />
      {core && !core.profile.vowifi && (
        <Callout tone="info" title="Wi-Fi calling is off in the packet core profile">
          The IMS still recognises phones that arrive over Wi-Fi. Turn it on in{" "}
          <SectionLink to="core" goto={goto}>
            Core and ePDG
          </SectionLink>{" "}
          to get the setup checklist and the Wi-Fi checks written for your core
          and ePDG.
        </Callout>
      )}

      <Card>
        <CardHeader
          title="Now"
          description="Read from the P-CSCF, the IMS entry point phones register with, every 10 seconds."
          actions={
            core?.profile.vowifi && (
              <Badge tone="neutral" title="The ePDG the setup checklist is written for">
                ePDG: {epdgLabel(core.profile.epdg)}
              </Badge>
            )
          }
        />
        {!healthAllowed ? (
          <p className="px-4 py-3 text-[12.5px] text-fg-muted">
            Your role can&apos;t read the live status (it needs services.read).
          </p>
        ) : healthError ? (
          <ErrorBox error={healthError} className="m-3" />
        ) : healthLoading || !a ? (
          <div className="flex items-center gap-3 px-4 py-4 text-[13px] text-fg-muted">
            <Spinner /> Asking the P-CSCF…
          </div>
        ) : (
          <div className="grid grid-cols-2 gap-px bg-line md:grid-cols-4">
            <Stat
              label="Phones on Wi-Fi now"
              value={a.available ? a.wifi.toLocaleString() : "—"}
              hint={a.available ? "registered through the ePDG" : a.reason || "not known"}
              tone={a.available ? undefined : "muted"}
            />
            <Stat
              label="Refused on Wi-Fi, last day"
              value={a.available ? refused.length.toLocaleString() : "—"}
              hint={refused.length > 0 ? "wrong APN: see below" : "wrong APN"}
              tone={refused.length > 0 ? "warn" : a.available ? undefined : "muted"}
            />
            <Stat
              label="ePDG check"
              value={probe ? epdgStatus[probe.status].label : liveProbe ? "Not run yet" : "Off"}
              hint={probe ? probe.target : "read-only DNS and IKEv2 probe"}
              tone={probe ? epdgStatus[probe.status].tone : "muted"}
            />
            <Stat
              label="Call QoS on Wi-Fi"
              value={qosWord(liveQoS)}
              hint={
                state.deployed
                  ? state.live && state.live.qos !== state.wifi.qos
                    ? `saved: ${qosWord(state.wifi.qos).toLowerCase()}, not deployed`
                    : "deployed"
                  : "not deployed"
              }
            />
          </div>
        )}
      </Card>

      {a && (
        <Card>
          <CardHeader
            title="Phones by access"
            description="Each registered phone, split by its access as the P-CSCF knows it now: what the phone's last request said, or a newer report from the packet core. A phone drops out the moment its registration ends. Phones on Wi-Fi are listed with the access point, the last mobile cell they saw and where their access is known from."
            actions={
              <Link to="/health" hash="wifi" className="text-[12.5px] text-accent hover:underline">
                All phones on Health
              </Link>
            }
          />
          <AccessCounts a={a} className="border-b border-line" />
          <AccessSources a={a} className="border-b border-line" />
          {!a.available ? (
            <p className="px-4 py-3 text-[12.5px] text-fg-muted">
              Phones by access aren&apos;t known right now
              {a.reason ? `: ${a.reason}` : ""}.
            </p>
          ) : wifiUEs.length === 0 ? (
            <p className="px-4 py-3 text-[12.5px] text-fg-muted">
              No phone is registered over Wi-Fi now.
            </p>
          ) : (
            <AccessTable ues={wifiUEs} />
          )}
          <p className="border-t border-line px-4 py-2.5 text-[12px] text-fg-muted">
            <PoolNote pools={a.ue_pools} />
          </p>
        </Card>
      )}

      {a && (
        <Card>
          <CardHeader
            title="Refused Wi-Fi registrations"
            description="A REGISTER that says Wi-Fi but comes from outside every declared UE pool is refused (403): the ePDG put the phone on another APN than ims. Kept for a day."
          />
          {refused.length > 0 ? (
            <div className="space-y-3 p-4">
              <WrongAPNPanel entries={refused} help={a.wrong_apn_help} link={false} />
              <p className="text-[12.5px] text-fg-muted">
                The fix is on the ePDG: see{" "}
                <SectionLink to="checklist" goto={goto}>
                  Setup checklist → The ePDG
                </SectionLink>{" "}
                and <DocsLink anchor="wrong-apn-refused-wi-fi-registrations">Wrong APN</DocsLink>{" "}
                in the documentation.
              </p>
            </div>
          ) : (
            <p className="flex items-center gap-2 px-4 py-3 text-[12.5px] text-fg-muted">
              <ResultIcon r="pass" /> No Wi-Fi registration was refused in the
              last day.
            </p>
          )}
        </Card>
      )}

      {healthAllowed && (
        <Card>
          <CardHeader
            title="ePDG check"
            description="Whether phones can find and reach the ePDG, seen from this host."
            actions={
              <Button size="sm" variant="outline" onClick={() => goto("check")}>
                <ScanSearch className="size-3.5" /> Settings
              </Button>
            }
          />
          {probe ? (
            <EPDGCheck r={probe} />
          ) : (
            <p className="px-4 py-3 text-[12.5px] text-fg-muted">
              {liveProbe
                ? "The ePDG check is on; its first result shows here in a moment."
                : state.wifi.epdg_probe.enabled
                  ? "The ePDG check is turned on but not deployed yet: deploy to run it."
                  : "The ePDG check is off. Turn it on to resolve the ePDG name the way phones do and send the ePDG one IKE_SA_INIT."}
            </p>
          )}
        </Card>
      )}

      <Card>
        <CardHeader title="Learn more" />
        <div className="space-y-3 p-4 text-[13px]">
          <p className="flex gap-2">
            <BookOpen className="mt-0.5 size-3.5 shrink-0 text-fg-muted" aria-hidden />
            <span>
              <DocsLink>Wi-Fi Calling documentation</DocsLink>
              <span className="text-fg-muted">
                : how it works, what the core, the ePDG and the Wi-Fi network
                need, the reference ePDGs and troubleshooting.
              </span>
            </span>
          </p>
          <EmergencyNote />
        </div>
      </Card>
    </div>
  );
}

/* ---------- Core and ePDG ---------- */

const epdgNote: Record<EPDGKind, string> = {
  vectorcore:
    "vectorcore-ePDG takes the APN from the phone, asks the PGW for the P-CSCF and carries dedicated bearers: call QoS \"same as cellular\" works with it. It is young (June 2026, one maintainer) and needs root, kernel 5.15 or later and an XDP-capable interface.",
  osmo:
    "osmo-epdg has no separate voice bearer per call, no Wi-Fi/LTE handover and no emergency support, and keeps the first APN each IMSI attached with until it restarts. Keep call QoS off with it.",
  generic:
    "The checklist then lists what any standards ePDG must do for EasyIMS: the APN from the phone, the P-CSCF through APCO, NAT traversal and the IKE proposals phones offer.",
};

function CoreSection({
  core,
  coreError,
  writable,
  qos,
  goto,
}: {
  core?: CoreState;
  coreError: unknown;
  writable: boolean;
  qos: WiFiSettings["qos"];
  goto: (s: WiFiSection) => void;
}) {
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: (patch: { vowifi?: boolean; epdg?: EPDGKind }) =>
      unwrap(
        api.PUT("/packet-core/profile", {
          body: profileBody(core!.profile, patch),
        }),
      ),
    onSuccess: (d, patch) => {
      qc.setQueryData(["packet-core"], d);
      toast.success(
        patch.vowifi === false
          ? "Saved: Wi-Fi calling is off in the packet core profile."
          : "Saved: the requirements and checks are written for this ePDG.",
      );
    },
  });
  if (coreError) return <ErrorBox error={coreError} />;
  if (!core) return <Spinner />;
  const p = core.profile;
  const epdg = (p.epdg ?? "vectorcore") as EPDGKind;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Wi-Fi calling in the packet core"
          description="Phones reach the IMS over Wi-Fi only through an ePDG and a 3GPP AAA in the packet core. Turning this on adds the Wi-Fi calling requirements to the core requirements sheet and the Wi-Fi checks to the packet core checks, written for the ePDG chosen below. It changes nothing on this host or on the core."
        />
        <div className="space-y-4 p-4">
          <label className="flex items-center gap-3 text-[13px] font-medium">
            <Switch
              checked={p.vowifi}
              disabled={!writable || save.isPending}
              onCheckedChange={(v) => save.mutate({ vowifi: v })}
              label="Wi-Fi calling (VoWiFi)"
            />
            Wi-Fi calling (VoWiFi)
            {save.isPending && <Spinner />}
          </label>
          <ErrorBox error={save.error} />
          {p.vowifi ? (
            <>
              <Field
                label="ePDG"
                hint="The core's ePDG (evolved Packet Data Gateway) ends the encrypted tunnel phones open over Wi-Fi. The setup checklist and the checks are written for the one chosen here. EasyIMS never sets it up."
              >
                <Select
                  value={epdg}
                  disabled={!writable || save.isPending}
                  onChange={(e) => save.mutate({ epdg: e.target.value as EPDGKind })}
                >
                  {epdgOptions.map((o) => (
                    <option key={o.value} value={o.value}>
                      {o.label}
                    </option>
                  ))}
                </Select>
              </Field>
              <p className="text-[12.5px] text-fg-muted">{epdgNote[epdg]}</p>
              {epdg === "osmo" && qos === "cellular" && (
                <Callout tone="warn">
                  Call QoS for phones on Wi-Fi is set to same as cellular, which
                  osmo-epdg can&apos;t carry. Set it back to off in{" "}
                  <SectionLink to="qos" goto={goto}>
                    Call QoS
                  </SectionLink>
                  .
                </Callout>
              )}
            </>
          ) : (
            <p className="text-[12.5px] text-fg-muted">
              Off: the core requirements and checks leave Wi-Fi calling out. The
              IMS still recognises phones that arrive over Wi-Fi and applies the
              call QoS and pool rules below.
            </p>
          )}
          <p className="text-[12px] text-fg-subtle">
            Saved as soon as you change it, in the packet core profile (also
            shown on the{" "}
            <Link to="/packet-core" className={linkClass}>
              Packet core
            </Link>{" "}
            page). Nothing to deploy.
          </p>
        </div>
      </Card>

      <Card>
        <CardHeader title="What doesn't change for Wi-Fi" />
        <ul className="list-disc space-y-1.5 py-3 pr-4 pl-8 text-[12.5px] text-fg-muted">
          <li>
            There is no Wi-Fi APN (access point name) or Wi-Fi address pool.
            Phones on Wi-Fi get their address from the IMS APN&apos;s pool, as on
            LTE. A registration over Wi-Fi from outside the UE (phone) address
            pools declared under{" "}
            <Link to="/network" search={{ tab: "routes" }} className={linkClass}>
              Network → Routes
            </Link>{" "}
            is refused: it means the ePDG used another APN.
          </li>
          <li>
            Phones on Wi-Fi register with the same P-CSCF
            {core.site.pcscf_ip && (
              <>
                {" "}
                (<span className="mono text-fg">{core.site.pcscf_ip}</span>)
              </>
            )}
            , handed to them by the core through the ePDG.
          </li>
          <li>
            IPv6: keep the IMS APN IPv4-only. The P-CSCF and the other CSCFs
            listen on IPv4 only (an IPv6 P-CSCF isn&apos;t supported yet), and a
            phone on Wi-Fi prefers IPv6 when the APN offers it.
          </li>
        </ul>
      </Card>
    </div>
  );
}

/* ---------- Call QoS ---------- */

function QoSSection({
  w,
  set,
  state,
  epdg,
}: {
  w: WiFiSettings;
  set: (fn: (w: WiFiSettings) => void) => void;
  state: WiFiState;
  epdg?: string;
}) {
  const noPolicy = w.qos === "cellular" && !state.rx_enabled && !state.n5_enabled;
  const live = state.live?.qos;
  return (
    <Card>
      <CardHeader
        title="Call QoS for phones on Wi-Fi"
        description="QoS (quality of service) here means a voice bearer: a path through the packet core reserved for one call, requested by the P-CSCF over Rx (to the PCRF) or N5 (to the PCF)."
      />
      <div className="space-y-4 p-4">
        <Field
          label="QoS for phones on Wi-Fi"
          hint="Deploying a change here restarts only the P-CSCF."
        >
          <Select
            className="w-full"
            value={w.qos}
            onChange={(e) =>
              set((x) => void (x.qos = e.target.value as WiFiSettings["qos"]))
            }
          >
            <option value="off">
              Off: calls use the tunnel&apos;s default bearer (recommended)
            </option>
            <option value="cellular">
              Same as cellular: a voice bearer per call over Rx/N5
            </option>
          </Select>
        </Field>
        {state.deployed && live && live !== w.qos && (
          <p className="text-[12.5px] text-fg-muted">
            In force now: <span className="text-fg">{qosWord(live).toLowerCase()}</span>.
            Deploy to change it.
          </p>
        )}
        {noPolicy && (
          <Callout tone="warn">
            Rx and N5 are both off (IMS setup → Packet core), so calls on Wi-Fi
            get no voice bearer either way. Turn one of them on in{" "}
            <Link to="/ims" className={linkClass}>
              IMS setup
            </Link>
            , or leave QoS off.
          </Callout>
        )}
        {epdg === "osmo" && w.qos === "cellular" && (
          <Callout tone="warn">
            The packet core profile says the ePDG is osmo-epdg, which has no
            separate voice bearer per call: keep QoS off with it.
          </Callout>
        )}
        <ul className="list-disc space-y-1 pl-5 text-[12.5px] text-fg-muted">
          <li>
            Off: the P-CSCF sends no per-call Rx or N5 for phones on Wi-Fi, so
            their media stays on the default bearer of the ePDG&apos;s session.
            The safe choice when the ePDG has no dedicated bearers.
          </li>
          <li>
            Same as cellular: the PCRF installs the QCI 1 voice rule and the
            PGW sends a Create Bearer Request over S2b, which the ePDG must
            accept. A refused bearer can end the call. vectorcore-ePDG carries
            dedicated bearers; osmo-epdg doesn&apos;t.
          </li>
          <li>
            Either way the P-CSCF keeps its registration-time Rx subscription
            for phones on Wi-Fi; Open5GS accepts it on Wi-Fi from 2.7.7.
          </li>
        </ul>
      </div>
    </Card>
  );
}

/* ---------- ePDG check ---------- */

function CheckSection({
  w,
  set,
  state,
  result,
}: {
  w: WiFiSettings;
  set: (fn: (w: WiFiSettings) => void) => void;
  state: WiFiState;
  result?: Schemas["EPDGProbeResult"];
}) {
  const probe = w.epdg_probe;
  const addrErr = epdgAddressError(probe.address);
  const resErr = resolverError(probe.resolver);
  const live = state.live?.epdg_probe;
  const pending =
    state.deployed && live && JSON.stringify(live) !== JSON.stringify(probe);
  return (
    <>
      <Card>
        <CardHeader
          title="ePDG check"
          description="Shows on this page and on Health whether phones can find and reach the ePDG. It is read-only: one DNS lookup of the ePDG's name, then one IKE_SA_INIT to each address, the first message of the IKEv2 (Internet Key Exchange) handshake a phone sends to open its tunnel. No tunnel is set up and nothing changes on the ePDG. The result is kept for a minute."
        />
        <div className="space-y-4 p-4">
          <label className="flex items-center gap-3 text-[13px] font-medium">
            <Switch
              checked={probe.enabled}
              onCheckedChange={(v) => set((x) => void (x.epdg_probe.enabled = v))}
              label="Run the ePDG check"
            />
            Run the ePDG check
          </label>
          {(probe.enabled || addrErr || resErr) ? (
            <div className="grid gap-4 sm:grid-cols-2">
              <Field
                label="ePDG address"
                error={addrErr}
                hint="An IP address or host name. Leave empty to check the name phones build from the MCC and MNC."
              >
                <Input
                  className="mono"
                  value={probe.address}
                  placeholder={state.epdg_name}
                  aria-invalid={!!addrErr}
                  onChange={(e) =>
                    set((x) => void (x.epdg_probe.address = e.target.value.trim()))
                  }
                />
              </Field>
              <Field
                label="DNS server"
                error={resErr}
                hint="Ideally the one your Wi-Fi network gives phones, such as the router's address: phones look the ePDG up there. Leave empty to use this host's resolver."
              >
                <Input
                  className="mono"
                  value={probe.resolver}
                  placeholder="This host's resolver"
                  aria-invalid={!!resErr}
                  onChange={(e) =>
                    set((x) => void (x.epdg_probe.resolver = e.target.value.trim()))
                  }
                />
              </Field>
            </div>
          ) : (
            <p className="text-[12.5px] text-fg-muted">
              Off by default. Turn it on to choose the ePDG address and the DNS
              server to check with.
            </p>
          )}
          <p className="text-[12px] text-fg-subtle">
            These settings change no files and restart nothing. The check runs
            with the deployed settings: deploy after changing them.
            {pending && " The settings in force differ from these."}
          </p>
        </div>
      </Card>
      {result && (
        <Card>
          <CardHeader title="Last result" />
          <EPDGCheck r={result} />
        </Card>
      )}
    </>
  );
}

/* ---------- Setup checklist ---------- */

const stepIntro: Record<ChecklistKey, string> = {
  core: "Make these changes on the packet core's hosts.",
  epdg: "Set these on the ePDG and its AAA.",
  dns: "Add the record on the Wi-Fi network's DNS server: the router, dnsmasq, Unbound or whatever the Wi-Fi network hands to phones.",
  handsets: "Check each phone model before offering Wi-Fi calling.",
};

/** rowTitle drops the sheet's "Wi-Fi calling (ePDG): " prefix. */
const rowTitle = (t: string) => {
  const s = t.replace(/^Wi-Fi calling \(ePDG\): /, "");
  return s.charAt(0).toUpperCase() + s.slice(1);
};

function ChecklistSection({
  core,
  coreError,
  health,
  writable,
  goto,
}: {
  core?: CoreState;
  coreError: unknown;
  health?: WiFiHealth;
  writable: boolean;
  goto: (s: WiFiSection) => void;
}) {
  const qc = useQueryClient();
  const { copied, copy } = useCopied();
  const run = useMutation({
    mutationFn: () => unwrap(api.POST("/packet-core/checks")),
    onSuccess: (r) =>
      qc.setQueryData<CoreState>(["packet-core"], (old) =>
        old ? { ...old, checks: r } : old,
      ),
  });
  const ack = useMutation({
    mutationFn: (acks: string[]) =>
      unwrap(
        api.PUT("/packet-core/profile", {
          body: profileBody(core!.profile, { acks }),
        }),
      ),
    onSuccess: (d) => {
      qc.setQueryData(["packet-core"], d);
      run.mutate();
    },
  });
  if (coreError) return <ErrorBox error={coreError} />;
  if (!core) return <Spinner />;
  const p = core.profile;
  if (!p.vowifi) {
    return (
      <Callout tone="info" title="Wi-Fi calling is off in the packet core profile">
        Turn it on in{" "}
        <SectionLink to="core" goto={goto}>
          Core and ePDG
        </SectionLink>{" "}
        to get the checklist written for your core and ePDG: the core&apos;s
        settings, the ePDG&apos;s, the ePDG name on the Wi-Fi network and the
        handsets.
      </Callout>
    );
  }
  const acks = Object.keys(p.acks ?? {});
  const steps = checklist(core.sheet, core.checks?.items, acks);
  const a = health?.access;
  const probe = health?.epdg;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Setup outside EasyIMS"
          description={
            core.checks
              ? `What the packet core, the ePDG, the Wi-Fi network and the handsets need, filled in with this installation's values. Checks last run ${fmtRelative(core.checks.at)}.`
              : "What the packet core, the ePDG, the Wi-Fi network and the handsets need, filled in with this installation's values. Run the checks to see what can be verified from here."
          }
          actions={
            <Button
              size="sm"
              variant="primary"
              loading={run.isPending}
              onClick={() => run.mutate()}
            >
              <Play className="size-3.5" /> Run checks
            </Button>
          }
        />
        <ErrorBox error={run.error ?? ack.error} className="m-3" />
        <ol className="divide-y divide-line">
          {steps.map((s, i) => (
            <li key={s.key} className="flex items-center gap-3 px-4 py-2.5">
              <StepNumber n={i + 1} />
              <a
                href={`#wifi-step-${s.key}`}
                className="min-w-0 flex-1 text-[13px] font-medium hover:underline"
              >
                {stepTitle(s.key, p)}
              </a>
              <StepResult result={s.result} manual={!!s.ack} />
            </li>
          ))}
        </ol>
        <p className="border-t border-line px-4 py-2.5 text-[12px] text-fg-muted">
          The same requirements are in the core requirements sheet on the{" "}
          <Link to="/packet-core" className={linkClass}>
            Packet core
          </Link>{" "}
          page, which you can copy or download for whoever runs the core.
        </p>
      </Card>

      {steps.map((s, i) => (
        <Card key={s.key} id={`wifi-step-${s.key}`} className="scroll-mt-4">
          <CardHeader
            title={
              <span className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <StepNumber n={i + 1} />
                {stepTitle(s.key, p)}
                <StepResult result={s.result} manual={!!s.ack} />
              </span>
            }
            description={stepIntro[s.key]}
          />
          <div className="space-y-4 p-4">
            <StepLive
              k={s.key}
              access={a}
              probe={probe}
              goto={goto}
            />
            {s.checks.length > 0 && (
              <ul className="space-y-2">
                {s.checks.map((c) => (
                  <CheckRow
                    key={c.id}
                    c={c}
                    ack={
                      s.ack && c.id === `ack_${s.ack}` && writable
                        ? {
                            confirmed: acks.includes(s.ack),
                            busy: ack.isPending,
                            toggle: () => ack.mutate(toggleAck(acks, s.ack!)),
                          }
                        : undefined
                    }
                  />
                ))}
              </ul>
            )}
            {s.checks.length === 0 && s.ack && writable && (
              <div className="flex items-center justify-between gap-3 rounded-md border border-line bg-surface-2 px-3 py-2 text-[12.5px]">
                <span className="text-fg-muted">
                  This can&apos;t be checked from the IMS side: confirm it once
                  it&apos;s done.
                </span>
                <Button
                  size="sm"
                  variant={acks.includes(s.ack) ? "ghost" : "secondary"}
                  loading={ack.isPending}
                  onClick={() => ack.mutate(toggleAck(acks, s.ack!))}
                >
                  {acks.includes(s.ack) ? "Undo" : "Confirm"}
                </Button>
              </div>
            )}
            {s.rows.map((r) => (
              <details
                key={r.id}
                open={s.result !== "pass"}
                className="group rounded-md border border-line"
              >
                <summary className="flex cursor-pointer list-none items-baseline gap-2 px-3 py-2 text-[13px] font-medium select-none hover:bg-surface-2">
                  <span className="text-fg-subtle transition-transform group-open:rotate-90">
                    ›
                  </span>
                  <span className="min-w-0 flex-1">{rowTitle(r.title)}</span>
                  <span className="text-[11.5px] font-normal text-fg-subtle tabular-nums">
                    requirement {r.id}
                  </span>
                </summary>
                <div className="border-t border-line px-3 py-3">
                  <RequirementBody r={r} copied={copied} onCopy={copy} badge={false} />
                </div>
              </details>
            ))}
          </div>
        </Card>
      ))}
    </div>
  );
}

function StepNumber({ n }: { n: number }) {
  return (
    <span className="grid size-5 shrink-0 place-items-center rounded-full border border-line bg-surface-2 text-[11px] font-semibold tabular-nums text-fg-muted">
      {n}
    </span>
  );
}

function StepResult({
  result,
  manual,
}: {
  result?: CoreCheck["result"];
  manual: boolean;
}) {
  if (!result) return <Badge>not checked yet</Badge>;
  const label = {
    pass: manual ? "confirmed" : "passed",
    warn: manual ? "to confirm" : "warning",
    fail: "failed",
    skip: "skipped",
  }[result];
  const tone = { pass: "ok", warn: "warn", fail: "err", skip: "neutral" } as const;
  return (
    <Badge tone={tone[result]}>
      <ResultIcon r={result} />
      {label}
    </Badge>
  );
}

function CheckRow({
  c,
  ack,
}: {
  c: CoreCheck;
  ack?: { confirmed: boolean; busy: boolean; toggle: () => void };
}) {
  return (
    <li className="flex gap-3 rounded-md border border-line px-3 py-2">
      <ResultIcon r={c.result} />
      <div className="min-w-0 flex-1">
        <p className="text-[13px] font-medium">{c.title}</p>
        <p className="text-[12.5px] text-fg-muted">{c.detail}</p>
        {c.fix && c.result !== "pass" && (
          <p className="mt-0.5 text-[12.5px] text-fg">{c.fix}</p>
        )}
      </div>
      {ack && (
        <Button
          size="sm"
          variant={ack.confirmed ? "ghost" : "secondary"}
          loading={ack.busy}
          onClick={ack.toggle}
        >
          {ack.confirmed ? "Undo" : "Confirm"}
        </Button>
      )}
    </li>
  );
}

/** StepLive is what this host sees now for a step, from Health's data:
 * refused Wi-Fi registrations, the ePDG check and its DNS lookup. */
function StepLive({
  k,
  access,
  probe,
  goto,
}: {
  k: ChecklistKey;
  access?: WiFiHealth["access"];
  probe?: Schemas["EPDGProbeResult"];
  goto: (s: WiFiSection) => void;
}) {
  const box = "rounded-md border px-3 py-2 text-[12.5px]";
  if (k === "core" && access?.available) {
    const n = access.wrong_apn.length;
    return (
      <div
        className={cn(
          box,
          n > 0 ? "border-warn/40 bg-warn-soft" : "border-line bg-surface-2",
        )}
      >
        <span className="font-medium">Live: </span>
        {n > 0 ? (
          <>
            {n} phone{n === 1 ? "" : "s"} refused on Wi-Fi in the last day for
            the wrong APN.{" "}
            <SectionLink to="overview" goto={goto}>
              See who
            </SectionLink>
          </>
        ) : (
          <>
            {access.wifi} phone{access.wifi === 1 ? "" : "s"} on Wi-Fi now, none
            refused for the wrong APN in the last day.
          </>
        )}
      </div>
    );
  }
  if ((k === "epdg" || k === "dns") && !probe) {
    return (
      <div className={cn(box, "border-line bg-surface-2 text-fg-muted")}>
        <span className="font-medium text-fg">Live: </span>
        the ePDG check is off or hasn&apos;t run.{" "}
        <SectionLink to="check" goto={goto}>
          Turn it on
        </SectionLink>{" "}
        to {k === "dns" ? "resolve the ePDG name through the Wi-Fi network's DNS server" : "send the ePDG one IKE_SA_INIT"} from here.
      </div>
    );
  }
  if (k === "epdg" && probe) {
    const st = epdgStatus[probe.status];
    return (
      <div className={cn(box, "space-y-1 border-line bg-surface-2")}>
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-medium">Live ePDG check:</span>
          <Badge tone={st.tone}>{st.label}</Badge>
          <span className="mono">{probe.target}</span>
          <span className="text-fg-muted" title={fmtTime(probe.checked_at)}>
            {fmtRelative(probe.checked_at)}
          </span>
        </div>
        <p className="text-fg-muted">{probe.summary}</p>
      </div>
    );
  }
  if (k === "dns" && probe) {
    return (
      <div className={cn(box, "space-y-2 border-line bg-surface-2")}>
        <span className="font-medium">Live DNS lookup (ePDG check):</span>
        {probe.dns ? (
          <EPDGDNS dns={probe.dns} />
        ) : (
          <p className="text-fg-muted">
            The check uses an IP address, so it doesn&apos;t look the name up.
            Clear the address in the ePDG check to test the name phones use.
          </p>
        )}
      </div>
    );
  }
  return null;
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
        A change to the call QoS for phones on Wi-Fi restarts only the P-CSCF,
        which loses its registrations: most phones register again on their
        own. The ePDG check&apos;s settings change no files and restart
        nothing.
      </Callout>
      {problems.length > 0 && (
        <Callout tone="err" title="Fix the problems listed above first">
          Deployment refuses settings with problems.
        </Callout>
      )}
      {missing.length > 0 && (
        <Callout tone="warn" title="Software missing on this host">
          <ul className="list-disc pl-5">
            {missing.map((p) => (
              <li key={p.name}>
                {p.name}: {p.detail}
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
        confirmTitle="Deploy the Wi-Fi calling settings?"
        confirmLead="Writes the files above, then restarts only the services listed."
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
    void qc.invalidateQueries({ queryKey: ["wifi"] });
    void qc.invalidateQueries({ queryKey: ["ims-site"] });
    void qc.invalidateQueries({ queryKey: ["ims-health"] });
  }, [done, qc]);
  return (
    <DeployStep
      jobId={jobId}
      onBack={onBack}
      successText="Deployed: the P-CSCF and the ePDG check use the new Wi-Fi calling settings."
    />
  );
}
