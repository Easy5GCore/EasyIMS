// MMTel settings (ADR-0029): the TAS, the supplementary services it
// offers, what new subscribers start with, Ut for phones, conferences,
// voicemail (ADR-0033) and the codes phones without Ut dial.
import { SectionLayout } from "@/components/layout/SectionLayout";
import { pageSections } from "@/lib/sectionpages";
import { useSection } from "@/components/layout/useSection";
import type { SectionItem } from "@/lib/sectionnav";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useBlocker } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  ExternalLink,
  PhoneForwarded,
  Play,
  Save,
  Undo2,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn } from "@/lib/utils";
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
  PageActionBar,
  PageHeader,
  Select,
  Spinner,
  Switch,
  Textarea,
} from "@/components/ui";
import { CompiledBanner, FleetSection } from "@/components/mmtel/fleet";
import { HistoryButton } from "@/components/history/SettingsHistory";
import { DeployStep, ReviewStep } from "@/components/config/SiteDeploy";
import { useJob } from "@/components/config/JobProgress";
import { useLiveQuery } from "@/lib/live";

type MMTel = Schemas["MMTel"];
type MMTelState = Schemas["MMTelState"];
type Site = Schemas["Site"];

type BaseKey = "overview" | "services" | "fleet" | "defaults" | "ut" | "conference" | "voicemail" | "codes" | "advanced";
type SectionKey = BaseKey | "review" | "deploy";

/** validateMMTelSearch: /mmtel?section=voicemail opens a section. */
export function validateMMTelSearch(s: Record<string, unknown>): { section?: string } {
  return typeof s.section === "string" ? { section: s.section } : {};
}

const strip = (m: MMTel): MMTel => {
  const { $schema: _s, ...rest } = m as MMTel & { $schema?: string };
  return rest;
};
const lines = (v: string[]) => v.join("\n");
const unlines = (v: string) =>
  v
    .split(/[\n,]/)
    .map((x) => x.trim())
    .filter(Boolean);

export function MMTelPage() {
  const can = useCan();
  const writable = can("config.write");
  const qc = useQueryClient();
  const st = useQuery({
    queryKey: ["mmtel"],
    queryFn: () => unwrap(api.GET("/mmtel")),
  });
  const [work, setWork] = useState<MMTel>();
  const [base, setBase] = useState<string>();
  const items: SectionItem<BaseKey>[] = pageSections<BaseKey>("/mmtel").map((s) => ({
    ...s,
    ...({}),
  }));
  const [picked, selectSection] = useSection("/mmtel", items);
  // Review and Deploy are the Review & deploy button's steps: shown in place of the section until another is picked.
  const [apply, setApply] = useState<"review" | "deploy">();
  const section: SectionKey = apply ?? picked;
  const setSection = (k: SectionKey) => {
    if (k === "review" || k === "deploy") setApply(k);
    else {
      setApply(undefined);
      selectSection(k);
    }
  };
  const [jobId, setJobId] = useState<number>();
  const [toReview, setToReview] = useState(false);

  const load = (m: MMTel) => {
    const w = strip(m);
    setWork(w);
    setBase(JSON.stringify(w));
  };
  useEffect(() => {
    if (st.data && !work) load(st.data.mmtel);
  }, [st.data, work]);
  const dirty = useMemo(
    () => !!work && base !== undefined && JSON.stringify(work) !== base,
    [work, base],
  );

  const save = useMutation({
    mutationFn: (m: MMTel) => unwrap(api.PUT("/mmtel", { body: m })),
    onSuccess: (d) => {
      qc.setQueryData(["mmtel"], d);
      load(d.mmtel);
      void qc.invalidateQueries({ queryKey: ["ims-site"] });
    },
  });
  const deploy = useMutation({
    mutationFn: (overwrite: string[]) =>
      unwrap(
        api.POST("/mmtel/deploy", {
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
  const state: MMTelState = st.data;
  const set = (fn: (m: MMTel) => void) =>
    setWork((cur) => {
      const n = structuredClone(cur!);
      fn(n);
      return n;
    });
  const saveNow = async () => {
    if (!dirty || !writable) return true;
    try {
      await save.mutateAsync(work);
      return true;
    } catch {
      return false;
    }
  };
  const review = async () => {
    setToReview(true);
    const ok = await saveNow();
    setToReview(false);
    if (ok) setSection("review");
  };
  const editing =
    section !== "review" && section !== "deploy" && section !== "overview";

  return (
    <SectionLayout id="mmtel" title="MMTel" sections={items} current={section as BaseKey} onSelect={setSection}>
    <Page>
      <PageHeader
        icon={<PhoneForwarded className="size-4.5" />}
        title="MMTel services"
        description="Supplementary services for VoLTE and VoNR calls: call forwarding, barring, caller ID, Do Not Disturb, and the Ut interface phones use to change them. The TAS (kamailio-tas) applies them to calls; easyims-mmtel keeps each subscriber's settings. Saved to the IMS site draft; nothing is live until it is deployed."
        actions={
          <>
            <HistoryButton kind="site" />
            <GrafanaLink />
          </>
        }
      />
      <ErrorBox error={save.error} className="mb-4" />
      <CompiledBanner enabled={state.mmtel.enabled && state.deployed} />
      {state.problems.length > 0 && (
        <Callout
          tone="warn"
          title="The saved settings have problems"
          className="mb-4"
        >
          <ul className="list-disc space-y-0.5 pl-5">
            {state.problems.map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>
          <p className="mt-1.5 text-xs text-fg-muted">
            Deployment refuses settings with problems.
            {dirty &&
              " These are the saved settings: save to check your changes."}
          </p>
        </Callout>
      )}



        <div className="min-w-0">
          {section === "overview" && (
            <Overview
              state={state}
              m={work}
              set={set}
              writable={writable}
              goto={setSection}
            />
          )}
          {editing && (
            <fieldset disabled={!writable} className="min-w-0 space-y-4">
              {section === "services" && (
                <ServicesSection m={work} set={set} state={state} />
              )}
              {section === "fleet" && <FleetSection />}
              {section === "defaults" && <DefaultsSection m={work} set={set} />}
              {section === "ut" && (
                <UtSection m={work} set={set} state={state} />
              )}
              {section === "conference" && (
                <ConferenceSection m={work} set={set} state={state} />
              )}
              {section === "voicemail" && (
                <VoicemailSection m={work} set={set} state={state} />
              )}
              {section === "codes" && (
                <FeatureCodesSection m={work} set={set} />
              )}
              {section === "advanced" && <AdvancedSection m={work} set={set} />}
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
          {section === "deploy" && (
            <DeploySection jobId={jobId} onBack={() => void review()} />
          )}
        </div>

      <Confirm
        open={blocker.status === "blocked"}
        onOpenChange={(v) => !v && blocker.reset?.()}
        title="Leave without saving?"
        confirmLabel="Discard changes"
        danger
        onConfirm={() => blocker.proceed?.()}
      >
        Your MMTel changes are not saved and will be lost.
      </Confirm>
      <PageActionBar>
        {state.deployed ? (
          <Badge tone="ok">deployed</Badge>
        ) : (
          <Badge>not deployed</Badge>
        )}
        {work.enabled ? (
          <Badge tone="accent">on</Badge>
        ) : (
          <Badge>off</Badge>
        )}
        {!writable && <Badge>read-only</Badge>}
        {dirty && (
          <Badge tone="warn">
            <Dot tone="warn" /> unsaved changes
          </Badge>
        )}
        {writable && dirty && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => load(state.mmtel)}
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
            <Play className="size-3.5" /> Review & deploy
          </Button>
        )}
      </PageActionBar>
    </Page>
    </SectionLayout>
  );
}

type SectionProps = { m: MMTel; set: (fn: (m: MMTel) => void) => void };

function Row({
  label,
  hint,
  children,
}: {
  label: string;
  hint?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="flex items-start justify-between gap-6 border-b border-line px-4 py-2.5 last:border-b-0">
      <div className="min-w-0">
        <div className="text-[13px] font-medium">{label}</div>
        {hint && <div className="mt-0.5 text-[12px] text-fg-muted">{hint}</div>}
      </div>
      <div className="shrink-0">{children}</div>
    </div>
  );
}

function Num({
  value,
  onChange,
  min,
  max,
  className,
}: {
  value: number;
  onChange: (v: number) => void;
  min?: number;
  max?: number;
  className?: string;
}) {
  return (
    <Input
      type="number"
      min={min}
      max={max}
      value={value}
      onChange={(e) => onChange(Number(e.target.value))}
      className={cn("w-28", className)}
    />
  );
}

const MMTEL_DASHBOARD = "easyims-mmtel";

function GrafanaLink() {
  const can = useCan();
  const q = useQuery({
    queryKey: ["observability"],
    queryFn: () => unwrap(api.GET("/observability")),
    enabled: can("services.read"),
    staleTime: 60_000,
  });
  const board = q.data?.dashboards.find((b) => b.uid === MMTEL_DASHBOARD);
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

/* ---------- Overview ---------- */

function Overview({
  state,
  m,
  set,
  writable,
  goto,
}: SectionProps & {
  state: MMTelState;
  writable: boolean;
  goto: (s: SectionKey) => void;
}) {
  const status = useLiveQuery({
    topic: "status:mmtel",
    queryKey: ["mmtel-status"],
    queryFn: () => unwrap(api.GET("/mmtel/status")),
    enabled: state.mmtel.enabled && state.deployed,
    refetchInterval: 5000,
    retry: false,
  });
  const qc = useQueryClient();
  const provision = useMutation({
    mutationFn: () => unwrap(api.POST("/mmtel/provision")),
    onSuccess: (r) => {
      toast.success(
        `${r.created} of ${r.total} subscribers got the default services.`,
      );
      void qc.invalidateQueries({ queryKey: ["mmtel-status"] });
    },
  });
  const s = status.data;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="MMTel application server"
          description="Turning it on adds the TAS to every subscriber's iFCs (registrations, outgoing and incoming calls), so the HSS and the S-CSCF send calls through it. If it stops answering, calls continue without services."
          actions={
            <Switch
              checked={m.enabled}
              disabled={!writable}
              onCheckedChange={(v) => set((x) => void (x.enabled = v))}
              label="MMTel"
            />
          }
        />
        <div className="space-y-2 px-4 py-3 text-[13px]">
          {state.external_as && (
            <Callout tone="warn" title="An external application server is set">
              IMS setup sends calls to{" "}
              <span className="mono">{state.external_as}</span>. Clear it there
              before turning the built-in TAS on.
            </Callout>
          )}
          <div className="grid gap-x-8 gap-y-1 md:grid-cols-2">
            <span>
              TAS: <span className="mono">sip:tas.{state.domain}</span> on{" "}
              <span className="mono">
                {m.ip}:{m.port}
              </span>
            </span>
            <span>
              Ut:{" "}
              {m.ut.enabled ? (
                <span className="mono">
                  http://{state.xcap_names[0] ?? "xcap." + state.domain}
                  {m.ut.port !== 80 && ":" + m.ut.port}/
                </span>
              ) : (
                <span className="text-fg-muted">off</span>
              )}
            </span>
          </div>
        </div>
      </Card>

      {state.mmtel.enabled && state.deployed && (
        <Card>
          <CardHeader
            title="Live"
            actions={
              writable && (
                <Button
                  variant="outline"
                  size="sm"
                  loading={provision.isPending}
                  onClick={() => provision.mutate()}
                >
                  Give every subscriber the default services
                </Button>
              )
            }
          />
          <ErrorBox error={status.error ?? provision.error} className="m-3" />
          {s && (
            <div className="grid grid-cols-2 gap-px bg-line md:grid-cols-4">
              <Stat label="Subscribers with services" value={s.documents} />
              <Stat label="Phones registered for Ut" value={s.ut_bindings} />
              <Stat label="Call decisions" value={s.decisions} />
              <Stat
                label="Decision errors"
                value={s.decide_errors}
                tone={s.decide_errors > 0 ? "warn" : undefined}
              />
              <Stat label="Ut requests" value={s.ut_requests} />
              <Stat label="Ut refused" value={s.ut_denied} />
              <Stat label="Forwarding always on" value={s.active.cfu ?? 0} />
              <Stat label="Do Not Disturb" value={s.active.dnd ?? 0} />
              {s.conference && (
                <>
                  <Stat
                    label="Conferences now"
                    value={s.conference.conferences}
                  />
                  <Stat
                    label="People in conferences"
                    value={s.conference.participants}
                  />
                  <Stat
                    label="Conference subscriptions"
                    value={s.conference.subscriptions}
                  />
                  <div className="bg-surface px-4 py-3">
                    <div className="text-[11.5px] text-fg-muted">
                      Conference focus
                    </div>
                    <div
                      className={cn(
                        "mt-0.5 text-[15px] font-semibold",
                        !s.conference.connected && "text-warn",
                      )}
                    >
                      {s.conference.connected ? "Connected" : "Not reachable"}
                    </div>
                  </div>
                </>
              )}
            </div>
          )}
        </Card>
      )}

      <Card>
        <CardHeader title="What phones need" />
        <ul className="list-disc space-y-1.5 py-3 pr-4 pl-8 text-[13px]">
          <li>
            Calls: nothing. Forwarding, barring and caller ID work for every
            VoLTE phone once MMTel is deployed; set them per subscriber on the
            subscriber's <em>Supplementary services</em> tab.
          </li>
          <li>
            Changing settings from the phone (Ut/XCAP): the phone must have Ut
            enabled (many do not for test PLMNs such as 001/01) and reach{" "}
            <span className="mono">
              {state.xcap_names.join(", ") || "xcap." + state.domain}
            </span>{" "}
            through its IMS, internet or xcap APN. The packet core must route
            that APN's addresses to this host.
          </li>
          <li>
            A phone that answers 403 for Ut stops trying until it restarts: see{" "}
            <button
              type="button"
              className="text-accent hover:underline"
              onClick={() => goto("ut")}
            >
              Ut
            </button>{" "}
            for how phones prove who they are.
          </li>
          <li>
            <Link
              to="/docs/$section/$slug"
              params={{ section: "ims", slug: "mmtel" }}
              className="text-accent hover:underline"
            >
              MMTel documentation
            </Link>
          </li>
        </ul>
      </Card>
    </div>
  );
}

function Stat({
  label,
  value,
  tone,
}: {
  label: string;
  value: number;
  tone?: "warn";
}) {
  return (
    <div className="bg-surface px-4 py-3">
      <div className="text-[11.5px] text-fg-muted">{label}</div>
      <div
        className={cn(
          "mt-0.5 text-[15px] font-semibold tabular-nums",
          tone === "warn" && "text-warn",
        )}
      >
        {Math.round(value)}
      </div>
    </div>
  );
}

/* ---------- Services ---------- */

function ServicesSection({
  m,
  set,
  state,
}: SectionProps & { state: MMTelState }) {
  const sv = m.services;
  const sw = (
    k: "cdiv" | "icb" | "ocb" | "oir" | "oip" | "tir",
    label: string,
    hint: string,
  ) => (
    <Row label={label} hint={hint}>
      <Switch
        checked={sv[k]}
        onCheckedChange={(v) => set((x) => void (x.services[k] = v))}
        label={label}
      />
    </Row>
  );
  return (
    <>
      <Card>
        <CardHeader
          title="Services the network applies"
          description="A service switched off here is ignored for every subscriber, whatever their settings say."
        />
        {sw(
          "cdiv",
          "Call forwarding (CDIV)",
          "Unconditional, busy, no reply, not reachable, not registered",
        )}
        {sw(
          "icb",
          "Incoming call barring (ICB)",
          "All incoming, anonymous call rejection",
        )}
        {sw(
          "ocb",
          "Outgoing call barring (OCB)",
          "All outgoing, international, international except home country",
        )}
        {sw(
          "oir",
          "Caller ID restriction (OIR/CLIR)",
          "Subscribers may hide their number",
        )}
        {sw(
          "oip",
          "Caller ID presentation (OIP)",
          "Subscribers may choose not to see callers' numbers",
        )}
        {sw(
          "tir",
          "Connected number (TIP/TIR)",
          "Subscribers may hide their number when answering",
        )}
      </Card>
      <Card>
        <CardHeader title="Forwarding rules" />
        <Row
          label="Most forwards per call"
          hint="Stops forwarding loops (TS 24.604); 1–10"
        >
          <Num
            value={sv.max_diversions}
            min={1}
            max={10}
            onChange={(v) => set((x) => void (x.services.max_diversions = v))}
          />
        </Row>
        <Row
          label="Not registered counts as not reachable"
          hint="A not-reachable rule also forwards calls to a phone that is off, when there is no not-registered rule"
        >
          <Switch
            checked={sv.unregistered_is_unreachable}
            onCheckedChange={(v) =>
              set((x) => void (x.services.unregistered_is_unreachable = v))
            }
          />
        </Row>
        <Row
          label="Tell the caller (181)"
          hint="Send 181 Call Is Being Forwarded when the rule asks the caller to be told"
        >
          <Switch
            checked={sv.notify_181}
            onCheckedChange={(v) =>
              set((x) => void (x.services.notify_181 = v))
            }
          />
        </Row>
        <Row
          label="Add a Diversion header"
          hint="RFC 5806, besides History-Info: for carriers and voicemail systems that need it"
        >
          <Switch
            checked={sv.diversion_header}
            onCheckedChange={(v) =>
              set((x) => void (x.services.diversion_header = v))
            }
          />
        </Row>
        <Row
          label="Numbers only"
          hint="Forwarding targets must be telephone numbers, not SIP addresses"
        >
          <Switch
            checked={sv.numbers_only}
            onCheckedChange={(v) =>
              set((x) => void (x.services.numbers_only = v))
            }
          />
        </Row>
        <div className="px-4 py-3">
          <Field
            label="Numbers calls may never be forwarded to"
            hint={`One per line. The emergency numbers (${state.emergency_numbers.join(", ") || "none set"}) are always refused.`}
          >
            <Textarea
              rows={3}
              className="mono"
              value={lines(sv.forbidden_targets)}
              onChange={(e) =>
                set(
                  (x) =>
                    void (x.services.forbidden_targets = unlines(
                      e.target.value,
                    )),
                )
              }
            />
          </Field>
        </div>
      </Card>
      <Card>
        <CardHeader
          title="Rule conditions"
          description="Phones can attach conditions to a forwarding or barring rule. Validity (date and time ranges) and lists of any number of callers are evaluated. Conditions that need presence, location or an external list are not."
        />
        <Row
          label="Time zone"
          hint="Reads the times of a rule's validity that carry no zone of their own (an IANA name such as Europe/Berlin; UTC by default)"
        >
          <Input
            className="w-56"
            list="mmtel-time-zones"
            value={sv.time_zone}
            onChange={(e) => set((x) => void (x.services.time_zone = e.target.value))}
            placeholder="UTC"
          />
          <datalist id="mmtel-time-zones">
            {["UTC", ...Intl.supportedValuesOf("timeZone")].map((z) => (
              <option key={z} value={z} />
            ))}
          </datalist>
        </Row>
        <Row
          label="Treat unknown barring conditions as a match"
          hint="A barring rule saved before this network refused such conditions (sphere, presence status, external list) bars when this is on. Off, the rule is skipped and the call goes through. Forwarding rules with these conditions never forward either way."
        >
          <Switch
            checked={sv.unknown_barring_match}
            onCheckedChange={(v) =>
              set((x) => void (x.services.unknown_barring_match = v))
            }
          />
        </Row>
      </Card>
      <UnsupportedRulesCard />
      <Card>
        <CardHeader title="Do Not Disturb" />
        <Row
          label="Response to callers"
          hint="What a caller of a subscriber in Do Not Disturb gets"
        >
          <Select
            value={String(sv.dnd_code)}
            onChange={(e) =>
              set(
                (x) =>
                  void (x.services.dnd_code = Number(e.target.value) as
                    480 | 486 | 603),
              )
            }
          >
            <option value="486">486 Busy Here (busy forwarding applies)</option>
            <option value="480">480 Temporarily Unavailable</option>
            <option value="603">603 Decline</option>
          </Select>
        </Row>
      </Card>
    </>
  );
}

/** UnsupportedRulesCard lists the subscribers whose stored rules have a condition the TAS cannot evaluate. */
function UnsupportedRulesCard() {
  const q = useQuery({
    queryKey: ["mmtel-unsupported"],
    queryFn: () => unwrap(api.GET("/mmtel/services/unsupported")),
    retry: false,
  });
  if (q.isLoading || q.error || !q.data || q.data.total === 0) return null;
  return (
    <Callout
      tone="warn"
      title={`${q.data.total} subscriber${q.data.total === 1 ? "" : "s"} with rules this network cannot evaluate`}
    >
      <p className="mb-2 text-xs">
        These rules were saved with a condition the TAS does not evaluate. A forwarding rule never forwards. A barring rule lets the call
        through unless "Treat unknown barring conditions as a match" is on. Open the subscriber's services to remove the condition.
      </p>
      <ul className="space-y-1 text-[12.5px]">
        {q.data.items.map((it) => (
          <li key={it.imsi}>
            <Link to="/subscribers/$imsi" params={{ imsi: it.imsi }} className="text-accent underline">
              {it.msisdn || it.imsi}
            </Link>
            {": "}
            {it.rules
              .map((r) => `${r.service} rule ${r.rule} (${r.conditions.join(", ")})`)
              .join("; ")}
          </li>
        ))}
      </ul>
    </Callout>
  );
}

/* ---------- Defaults ---------- */

function DefaultsSection({ m, set }: SectionProps) {
  const d = m.defaults;
  return (
    <Card>
      <CardHeader
        title="What a new subscriber starts with"
        description="Applies when a subscriber's services are first created (adding the subscriber, a phone's first Ut request, or provisioning). Existing subscribers keep theirs."
      />
      <Row
        label="No-reply time (seconds)"
        hint="Ringing before forwarding on no reply; 5–180"
      >
        <Num
          value={d.no_reply_timer}
          min={5}
          max={180}
          onChange={(v) => set((x) => void (x.defaults.no_reply_timer = v))}
        />
      </Row>
      <Row
        label="Own number on outgoing calls"
        hint="Caller ID restriction's default"
      >
        <Select
          value={d.oir}
          onChange={(e) =>
            set(
              (x) =>
                void (x.defaults.oir = e.target.value as
                  "restricted" | "not-restricted"),
            )
          }
        >
          <option value="not-restricted">Shown</option>
          <option value="restricted">Hidden</option>
        </Select>
      </Row>
      <Row label="Show callers' numbers (OIP)">
        <Switch
          checked={d.oip}
          onCheckedChange={(v) => set((x) => void (x.defaults.oip = v))}
        />
      </Row>
      <Row label="Show the answering party's number (TIP)">
        <Switch
          checked={d.tip}
          onCheckedChange={(v) => set((x) => void (x.defaults.tip = v))}
        />
      </Row>
      <Row label="Call waiting">
        <Switch
          checked={d.cw}
          onCheckedChange={(v) => set((x) => void (x.defaults.cw = v))}
        />
      </Row>
    </Card>
  );
}

/* ---------- Ut ---------- */

const authMethods: {
  key: "ims" | "digest" | "subnet";
  label: string;
  hint: string;
}[] = [
  {
    key: "ims",
    label: "Registered address",
    hint: "A request from the address the phone registered to IMS from is the phone (like IMS signalling, no password). Works when the phone uses Ut over the IMS APN.",
  },
  {
    key: "digest",
    label: "Ut password",
    hint: "HTTP Digest with a password set per subscriber. For phones using Ut over the internet APN; the password must be entered on the phone.",
  },
  {
    key: "subnet",
    label: "Trusted UE pools (labs only)",
    hint: "Any request from the listed pools may act for the subscriber it names. Anyone on those pools can change anyone's forwarding.",
  },
];

function UtSection({ m, set, state }: SectionProps & { state: MMTelState }) {
  const u = m.ut;
  const toggleAuth = (k: "ims" | "digest" | "subnet", on: boolean) =>
    set((x) => {
      const cur = x.ut.auth.filter((a) => a !== k);
      x.ut.auth = on
        ? (["ims", "digest", "subnet"] as const).filter(
            (a) => a === k || cur.includes(a),
          )
        : cur;
    });
  return (
    <>
      <Card>
        <CardHeader
          title="Ut (XCAP) for phones"
          description="Phones read and change their supplementary services over HTTP (TS 24.623). Off, the services still work and are managed here only."
          actions={
            <Switch
              checked={u.enabled}
              onCheckedChange={(v) => set((x) => void (x.ut.enabled = v))}
              label="Ut"
            />
          }
        />
        <div className="grid gap-4 px-4 py-3 md:grid-cols-3">
          <Field
            label="Address"
            hint={`Blank uses the P-CSCF's (${state.pcscf_ip}); also on the Network page's Service bindings tab`}
          >
            <Select
              value={u.ip ?? ""}
              onChange={(e) => set((x) => void (x.ut.ip = e.target.value))}
            >
              <option value="">P-CSCF address ({state.pcscf_ip})</option>
              {state.addresses
                .filter((a) => a.address !== state.pcscf_ip)
                .map((a) => (
                  <option key={a.address} value={a.address}>
                    {a.address} ({a.interface})
                  </option>
                ))}
            </Select>
          </Field>
          <Field
            label="HTTP port"
            hint="Phones use 80 unless configured otherwise"
          >
            <Num
              value={u.port}
              min={1}
              max={65535}
              onChange={(v) => set((x) => void (x.ut.port = v))}
              className="w-full"
            />
          </Field>
          <Field label="Requests a minute per phone" hint="10–10000">
            <Num
              value={u.rate_limit}
              min={10}
              max={10000}
              onChange={(v) => set((x) => void (x.ut.rate_limit = v))}
              className="w-full"
            />
          </Field>
        </div>
        <Row
          label="Also serve HTTPS"
          hint="With a self-signed certificate created on first start; phones rarely check it"
        >
          <div className="flex items-center gap-2">
            {u.tls && (
              <Num
                value={u.tls_port}
                min={1}
                max={65535}
                onChange={(v) => set((x) => void (x.ut.tls_port = v))}
              />
            )}
            <Switch
              checked={u.tls}
              onCheckedChange={(v) => set((x) => void (x.ut.tls = v))}
            />
          </div>
        </Row>
        <div className="px-4 py-3 text-[12.5px] text-fg-muted">
          Names:{" "}
          <span className="mono">
            {state.xcap_names.join(", ") || "set MCC and MNC in IMS setup"}
          </span>
          . The first is the 3GPP default XCAP root; DNS (BIND) answers both
          while Ut is on.
        </div>
      </Card>
      <Card>
        <CardHeader
          title="How phones prove who they are"
          description="Tried in this order. A phone that cannot prove it gets 403 (or a password challenge, if it has one)."
        />
        {authMethods.map((a) => (
          <Row key={a.key} label={a.label} hint={a.hint}>
            <Switch
              checked={u.auth.includes(a.key)}
              onCheckedChange={(v) => toggleAuth(a.key, v)}
              label={a.label}
            />
          </Row>
        ))}
        {u.auth.includes("subnet") && (
          <div className="px-4 py-3">
            <Field
              label="Trusted UE pools"
              hint="One prefix per line, e.g. 10.45.0.0/16"
            >
              <Textarea
                rows={3}
                className="mono"
                value={lines(u.trusted_subnets)}
                onChange={(e) =>
                  set(
                    (x) =>
                      void (x.ut.trusted_subnets = unlines(e.target.value)),
                  )
                }
              />
            </Field>
          </div>
        )}
      </Card>
      <Card>
        <CardHeader title="Compatibility" />
        <Row
          label="Accept phones' non-standard requests"
          hint="Missing namespace prefixes, a missing simservs step, an XCAP.3gpp.org path prefix"
        >
          <Switch
            checked={u.lenient}
            onCheckedChange={(v) => set((x) => void (x.ut.lenient = v))}
          />
        </Row>
        <Row
          label="Store conditions this network cannot evaluate"
          hint="A phone that saves a rule with a sphere, presence-status or external-list condition gets 409 (condition not supported by this network). On, the rule is stored instead, but it never forwards and bars only while the barring option on the Services page is on."
        >
          <Switch
            checked={u.store_unsupported}
            onCheckedChange={(v) => set((x) => void (x.ut.store_unsupported = v))}
          />
        </Row>
        <Row
          label="Create settings on first request"
          hint="A subscriber the HSS knows gets the default services when its phone first asks, instead of 404 (which some phones treat as 'not supported')"
        >
          <Switch
            checked={u.auto_create}
            onCheckedChange={(v) => set((x) => void (x.ut.auto_create = v))}
          />
        </Row>
      </Card>
    </>
  );
}

/* ---------- Conference ---------- */

function ConferenceSection({
  m,
  set,
  state,
}: SectionProps & { state: MMTelState }) {
  const c = m.conference;
  return (
    <>
      <Card>
        <CardHeader
          title="Three-way calling and conferences"
          description="The phone sends an INVITE to a conference factory URI; the TAS hands it to the focus (a second Asterisk that easyims-mmtel drives), which mixes the calls. Phones then add people with REFER (TS 24.147, TS 24.605)."
          actions={
            <Switch
              checked={c.enabled}
              onCheckedChange={(v) =>
                set((x) => void (x.conference.enabled = v))
              }
              label="Conferences"
            />
          }
        />
        <div className="space-y-1 px-4 pt-3 text-[13px] text-fg-muted">
          <p>
            Voice is mixed in AMR-WB, AMR, G.722 or G.711, whichever each phone
            offers first. Calls to people outside the IMS go out through the
            PSTN gateway like any call; a PSTN call already in progress is taken
            over without dialling again.
          </p>
        </div>
        <div className="grid gap-4 px-4 py-3 md:grid-cols-3">
          <Field label="Most participants" hint="3–32">
            <Num
              value={c.max_participants}
              min={3}
              max={32}
              onChange={(v) =>
                set((x) => void (x.conference.max_participants = v))
              }
              className="w-full"
            />
          </Field>
          <Field label="Media ports from">
            <Num
              value={c.rtp_port_min}
              onChange={(v) => set((x) => void (x.conference.rtp_port_min = v))}
              className="w-full"
            />
          </Field>
          <Field label="to">
            <Num
              value={c.rtp_port_max}
              onChange={(v) => set((x) => void (x.conference.rtp_port_max = v))}
              className="w-full"
            />
          </Field>
        </div>
        <div className="px-4 pb-3">
          <Field
            label="Extra factory URIs"
            hint={`One per line. Always recognised: ${state.factory_uris.join(", ")}`}
          >
            <Textarea
              rows={2}
              className="mono"
              value={lines(c.factory_uris)}
              onChange={(e) =>
                set(
                  (x) =>
                    void (x.conference.factory_uris = unlines(e.target.value)),
                )
              }
            />
          </Field>
        </div>
        <div className="border-t border-line">
          <Row
            label="Keep going after the person who started it hangs up"
            hint="While two others remain; otherwise the conference ends with its creator"
          >
            <Switch
              checked={c.keep_without_creator}
              onCheckedChange={(v) =>
                set((x) => void (x.conference.keep_without_creator = v))
              }
              label="Keep going after the person who started it hangs up"
            />
          </Row>
          <Row label="Tone when someone joins or leaves">
            <Switch
              checked={c.join_tones}
              onCheckedChange={(v) =>
                set((x) => void (x.conference.join_tones = v))
              }
              label="Tone when someone joins or leaves"
            />
          </Row>
        </div>
      </Card>
      <Card>
        <CardHeader
          title="Focus addresses"
          description="The focus and easyims-mmtel's conference listener talk only to the TAS, on this host. Conference URIs are sip:conf-…@conf.<domain>, which resolves to the TAS."
        />
        <div className="grid gap-4 px-4 py-3 md:grid-cols-4">
          <Field label="Focus SIP address" hint="Loopback">
            <Input
              value={c.ip}
              onChange={(e) =>
                set((x) => void (x.conference.ip = e.target.value))
              }
              className="mono"
            />
          </Field>
          <Field label="Focus SIP port">
            <Num
              value={c.port}
              min={1}
              max={65535}
              onChange={(v) => set((x) => void (x.conference.port = v))}
              className="w-full"
            />
          </Field>
          <Field
            label="Events port"
            hint="Subscriptions and REFERs outside the call (easyims-mmtel)"
          >
            <Num
              value={c.events_port}
              min={1}
              max={65535}
              onChange={(v) => set((x) => void (x.conference.events_port = v))}
              className="w-full"
            />
          </Field>
          <Field
            label="ARI port"
            hint="127.0.0.1; easyims-mmtel drives the focus"
          >
            <Num
              value={c.ari_port}
              min={1024}
              max={65535}
              onChange={(v) => set((x) => void (x.conference.ari_port = v))}
              className="w-full"
            />
          </Field>
        </div>
      </Card>
    </>
  );
}

/* ---------- Voicemail ---------- */

function VoicemailSection({
  m,
  set,
  state,
}: SectionProps & { state: MMTelState }) {
  const v = m.voicemail;
  const upd = (fn: (x: MMTel["voicemail"]) => void) =>
    set((x) => void fn(x.voicemail));
  return (
    <>
      <Card>
        <CardHeader
          title="Voicemail"
          description="Calls a subscriber does not take are recorded by a voicemail Asterisk, and phones show that messages are waiting. Each subscriber's mailbox is turned on, and its conditions chosen, on the subscriber's Voicemail tab (ADR-0033)."
          actions={
            <Switch
              checked={v.enabled}
              onCheckedChange={(on) => upd((x) => void (x.enabled = on))}
              label="Voicemail"
            />
          }
        />
        <div className="space-y-1 px-4 pt-3 text-[13px] text-fg-muted">
          <p>
            Turning voicemail on adds an iFC for message-waiting subscriptions,
            so the deployment restarts the S-CSCF and phones register again.
            Visual voicemail (the iPhone and Android voicemail lists) is
            carrier-provisioned and not offered: subscribers call the
            voicemail number.
          </p>
        </div>
        <div className="grid gap-4 px-4 py-3 md:grid-cols-3">
          <Field
            label="Voicemail number"
            hint="Digits (a star code works, but some phones keep star codes to themselves)"
          >
            <Input
              value={v.pilot}
              onChange={(e) => upd((x) => void (x.pilot = e.target.value))}
              className="mono"
            />
          </Field>
          <Field label="Longest message" hint="Seconds (10–3600)">
            <Num
              value={v.max_message_secs}
              min={10}
              max={3600}
              onChange={(n) => upd((x) => void (x.max_message_secs = n))}
              className="w-full"
            />
          </Field>
          <Field label="Shortest message kept" hint="Seconds (0–10)">
            <Num
              value={v.min_message_secs}
              min={0}
              max={10}
              onChange={(n) => upd((x) => void (x.min_message_secs = n))}
              className="w-full"
            />
          </Field>
          <Field label="Messages per mailbox" hint="New and heard (1–9999)">
            <Num
              value={v.max_messages}
              min={1}
              max={9999}
              onChange={(n) => upd((x) => void (x.max_messages = n))}
              className="w-full"
            />
          </Field>
          <Field
            label="Delete heard messages after"
            hint="Days; 0 keeps them"
          >
            <Num
              value={v.retention_days}
              min={0}
              max={3650}
              onChange={(n) => upd((x) => void (x.retention_days = n))}
              className="w-full"
            />
          </Field>
          <Field label="Shortest PIN" hint="Digits (4–10)">
            <Num
              value={v.pin_min}
              min={4}
              max={10}
              onChange={(n) => upd((x) => void (x.pin_min = n))}
              className="w-full"
            />
          </Field>
        </div>
        <div className="border-t border-line">
          <Row
            label="Calling your own number opens your mailbox"
            hint="From your own phone, like the voicemail number"
          >
            <Switch
              checked={v.own_number}
              onCheckedChange={(on) => upd((x) => void (x.own_number = on))}
              label="Calling your own number opens your mailbox"
            />
          </Row>
          <Row
            label="Declined calls go to voicemail"
            hint="A call the subscriber rejects (603) is treated as busy"
          >
            <Switch
              checked={v.decline_is_busy}
              onCheckedChange={(on) => upd((x) => void (x.decline_is_busy = on))}
              label="Declined calls go to voicemail"
            />
          </Row>
          <Row
            label="Say when each message was left"
            hint="Before playing it"
          >
            <Switch
              checked={v.envelope}
              onCheckedChange={(on) => upd((x) => void (x.envelope = on))}
              label="Say when each message was left"
            />
          </Row>
          <Row label="Say the caller's number" hint="Before each message">
            <Switch
              checked={v.say_caller_id}
              onCheckedChange={(on) => upd((x) => void (x.say_caller_id = on))}
              label="Say the caller's number"
            />
          </Row>
        </div>
      </Card>
      <Card>
        <CardHeader
          title="Message waiting"
          description="How phones learn that messages are waiting. Both are on by default: not every phone subscribes, and not every phone reads the SMS indication."
        />
        <div>
          <Row
            label="By SIP (message-summary subscriptions)"
            hint="Phones that subscribe (TS 24.606) get a NOTIFY at once and after every change"
          >
            <Switch
              checked={v.mwi_sip}
              onCheckedChange={(on) => upd((x) => void (x.mwi_sip = on))}
              label="By SIP"
            />
          </Row>
          <Row
            label="By SMS (special message indication)"
            hint="TS 23.040 indication through the built-in SMSC whenever the number of new messages changes; needs the built-in SMSC"
          >
            <Switch
              checked={v.mwi_sms}
              onCheckedChange={(on) => upd((x) => void (x.mwi_sms = on))}
              label="By SMS"
            />
          </Row>
          <Row
            label="SMS only to phones without a SIP subscription"
            hint="Off: every phone gets both"
          >
            <Switch
              checked={v.sms_only_unsubscribed}
              disabled={!v.mwi_sms}
              onCheckedChange={(on) =>
                upd((x) => void (x.sms_only_unsubscribed = on))
              }
              label="SMS only to phones without a SIP subscription"
            />
          </Row>
        </div>
      </Card>
      <Card>
        <CardHeader
          title="Addresses"
          description={`Voicemail and easyims-mmtel's message-waiting listener talk only to the TAS, on this host. Deposits go to sip:<mailbox>@vm.${state.domain}, a name that is not in DNS.`}
        />
        <div className="grid gap-4 px-4 py-3 md:grid-cols-5">
          <Field label="SIP address" hint="Loopback">
            <Input
              value={v.ip}
              onChange={(e) => upd((x) => void (x.ip = e.target.value))}
              className="mono"
            />
          </Field>
          <Field label="SIP port">
            <Num
              value={v.port}
              min={1}
              max={65535}
              onChange={(n) => upd((x) => void (x.port = n))}
              className="w-full"
            />
          </Field>
          <Field label="MWI port" hint="easyims-mmtel">
            <Num
              value={v.mwi_port}
              min={1}
              max={65535}
              onChange={(n) => upd((x) => void (x.mwi_port = n))}
              className="w-full"
            />
          </Field>
          <Field label="Media ports from">
            <Num
              value={v.rtp_port_min}
              onChange={(n) => upd((x) => void (x.rtp_port_min = n))}
              className="w-full"
            />
          </Field>
          <Field label="to">
            <Num
              value={v.rtp_port_max}
              onChange={(n) => upd((x) => void (x.rtp_port_max = n))}
              className="w-full"
            />
          </Field>
        </div>
      </Card>
    </>
  );
}

/* ---------- Advanced ---------- */

/* ---------- Dialled feature codes ---------- */

type FeatureCodes = MMTel["feature_codes"];
type CodeKey = Exclude<
  keyof FeatureCodes,
  "enabled" | "answer" | "announce" | "read_back" | "prompts"
>;
type PromptKey = keyof FeatureCodes["prompts"];

// The spoken confirmations' messages, with what the stock (Asterisk's own)
// recording says.
const promptRows: { k: PromptKey; label: string; says: string }[] = [
  { k: "cfu_on", label: "Forward all calls on", says: "“Call-Forward Unconditional. Activated.”" },
  { k: "cfu_off", label: "Forward all calls off", says: "“Call-Forward Unconditional. De-activated.”" },
  { k: "cfb_on", label: "Forward when busy on", says: "“Call-Forward on Busy. Activated.”" },
  { k: "cfb_off", label: "Forward when busy off", says: "“Call-Forward on Busy. De-activated.”" },
  { k: "cfnr_on", label: "Forward calls not answered on", says: "“Call-Forward on No Answer. Activated.”" },
  { k: "cfnr_off", label: "Forward calls not answered off", says: "“Call-Forward on No Answer. De-activated.”" },
  { k: "dnd_on", label: "Do Not Disturb on", says: "“Do not disturb. Activated.”" },
  { k: "dnd_off", label: "Do Not Disturb off", says: "“Do not disturb. De-activated.”" },
  { k: "acr_on", label: "Reject hidden numbers on", says: "“Activated.” (Asterisk has no prompt about hidden numbers)" },
  { k: "acr_off", label: "Reject hidden numbers off", says: "“De-activated.”" },
  { k: "number", label: "Before the forwarding number", says: "“Telephone number.”, then the number digit by digit" },
  { k: "not_available", label: "Service not available", says: "“That feature is not available on this line.”" },
  { k: "not_allowed", label: "Forwarding number not allowed", says: "“I'm sorry, that number is not valid.”" },
  { k: "bad_number", label: "Not a telephone number", says: "“I'm sorry, that number is not valid. Please check the number and dial again.”" },
  { k: "dial_number", label: "Number missing after the code", says: "“Please check the number and dial again.”" },
  { k: "dial_code_alone", label: "Number after a code that takes none", says: "“Your call cannot be completed as dialed. Please check the number and dial again.”" },
  { k: "try_later", label: "Change failed", says: "“I'm sorry. Please try your call again later.”" },
];

const changeCodes: {
  label: string;
  hint: string;
  on: CodeKey;
  off: CodeKey;
}[] = [
  {
    label: "Forward all calls",
    hint: "On: the code, then the number. The code alone forwards to the last number again.",
    on: "cfu_on",
    off: "cfu_off",
  },
  {
    label: "Forward when busy",
    hint: "On: the code, then the number",
    on: "cfb_on",
    off: "cfb_off",
  },
  {
    label: "Forward calls not answered",
    hint: "On: the code, then the number. The ringing time is the subscriber's no-reply time.",
    on: "cfnr_on",
    off: "cfnr_off",
  },
  {
    label: "Do Not Disturb",
    hint: "Callers get the Do Not Disturb response",
    on: "dnd_on",
    off: "dnd_off",
  },
  {
    label: "Reject calls from hidden numbers",
    hint: "Anonymous call rejection",
    on: "acr_on",
    off: "acr_off",
  },
];

function CodeInput({
  m,
  set,
  k,
}: SectionProps & {
  k: CodeKey;
}) {
  return (
    <Input
      value={m.feature_codes[k]}
      placeholder="off"
      aria-label={k}
      onChange={(e) =>
        set((x) => void (x.feature_codes[k] = e.target.value.trim()))
      }
      className="mono w-24"
    />
  );
}

function FeatureCodesSection({ m, set }: SectionProps) {
  const fc = m.feature_codes;
  return (
    <>
      <Card>
        <CardHeader
          title="Dialled feature codes"
          description="For phones without Ut: subscribers dial a code to change their services, or put a code before a number to hide or show their number on that call. The TAS sees the call before the S-CSCF routes star codes to the PSTN gateway; easyims-mmtel makes the change and records it in the subscriber's history."
          actions={
            <Switch
              checked={fc.enabled}
              onCheckedChange={(v) =>
                set((x) => void (x.feature_codes.enabled = v))
              }
              label="Feature codes"
            />
          }
        />
        <div className="space-y-1 px-4 pt-3 text-[13px] text-fg-muted">
          <p>
            A code is <span className="mono">*</span> or{" "}
            <span className="mono">#</span> and 1–4 digits; blank turns that one
            off. No code may start another, or one of the PSTN gateway's short
            codes. The number may follow the code directly, after a{" "}
            <span className="mono">*</span>, and may end in{" "}
            <span className="mono">#</span>.
          </p>
        </div>
        <div className="overflow-x-auto px-4 py-3">
          <table className="w-full text-[13px]">
            <thead className="text-left text-fg-muted">
              <tr>
                <th className="py-1 pr-3 font-medium">Service</th>
                <th className="py-1 pr-3 font-medium">On</th>
                <th className="py-1 pr-3 font-medium">Off</th>
              </tr>
            </thead>
            <tbody>
              {changeCodes.map((c) => (
                <tr key={c.on} className="border-t border-border align-top">
                  <td className="py-2 pr-3">
                    <div>{c.label}</div>
                    <div className="text-[12px] text-fg-muted">{c.hint}</div>
                  </td>
                  <td className="py-2 pr-3">
                    <CodeInput m={m} set={set} k={c.on} />
                  </td>
                  <td className="py-2 pr-3">
                    <CodeInput m={m} set={set} k={c.off} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </Card>
      <Card>
        <CardHeader
          title="Caller ID on one call"
          description="The code, then the number to call: the TAS takes the code off and the call goes on."
        />
        <Row
          label="Hide my number"
          hint="Whatever the subscriber's caller ID setting"
        >
          <CodeInput m={m} set={set} k="hide_once" />
        </Row>
        <Row
          label="Show my number"
          hint="For subscribers who hide it by default; also overrides the phone's own setting"
        >
          <CodeInput m={m} set={set} k="show_once" />
        </Row>
      </Card>
      <Card>
        <CardHeader title="After a change" />
        <Row
          label="Spoken confirmation"
          hint="The call is answered, a recording says what changed (or why the code was refused) and the call ends. The conference focus's Asterisk plays it: it runs while this is on, even with conferences off. The call is not routed on or charged. Per-call codes (hide or show the number) never play anything."
        >
          <Switch
            checked={fc.announce}
            onCheckedChange={(v) =>
              set((x) => void (x.feature_codes.announce = v))
            }
          />
        </Row>
        <Row
          label="Read the forwarding number back"
          hint="After a forwarding code: the “before the forwarding number” recording, then the number calls now go to, digit by digit"
        >
          <Switch
            checked={fc.read_back}
            disabled={!fc.announce}
            onCheckedChange={(v) =>
              set((x) => void (x.feature_codes.read_back = v))
            }
          />
        </Row>
        <Row
          label="Response that ends the call"
          hint="Without a spoken confirmation: the phone shows the call as ended with this response, whose text says what changed. A refused code gets 403, 404 or 484 with the reason."
        >
          <Select
            value={String(fc.answer)}
            onChange={(e) =>
              set(
                (x) =>
                  void (x.feature_codes.answer = Number(
                    e.target.value,
                  ) as FeatureCodes["answer"]),
              )
            }
          >
            <option value="603">603 (never retried elsewhere)</option>
            <option value="487">487 Request Terminated</option>
            <option value="486">486 Busy Here</option>
            <option value="480">480 Temporarily Unavailable</option>
            <option value="404">404 Not Found</option>
            <option value="403">403 Forbidden</option>
          </Select>
        </Row>
      </Card>
      {fc.announce && (
        <Card>
          <CardHeader
            title="Recordings"
            description="What each confirmation plays: Asterisk sound names without the extension, relative to /usr/share/asterisk/sounds/en; several play in order when joined with &. The stock ones are Asterisk's own English prompts (Allison Smith's voice). To use your own, put them beside these under your own names and name them here: see Replacing the recordings in the MMTel documentation."
          />
          <div className="overflow-x-auto px-4 py-3">
            <table className="w-full text-[13px]">
              <thead className="text-left text-fg-muted">
                <tr>
                  <th className="w-[42%] py-1 pr-3 font-medium">Message</th>
                  <th className="py-1 pr-3 font-medium">Recordings</th>
                </tr>
              </thead>
              <tbody>
                {promptRows.map((r) => (
                  <tr key={r.k} className="border-t border-border align-top">
                    <td className="py-2 pr-3">
                      <div>{r.label}</div>
                      <div className="text-[12px] text-fg-muted">
                        Stock: {r.says}
                      </div>
                    </td>
                    <td className="py-2 pr-3">
                      <Input
                        value={fc.prompts[r.k]}
                        aria-label={`Recordings: ${r.label}`}
                        onChange={(e) =>
                          set(
                            (x) =>
                              void (x.feature_codes.prompts[r.k] =
                                e.target.value.trim()),
                          )
                        }
                        className="mono w-full min-w-64"
                      />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="px-4 pb-3 text-[12px] text-fg-muted">
            <Link
              to="/docs/$section/$slug"
              params={{ section: "ims", slug: "mmtel" }}
              hash="spoken-confirmations"
              className="text-accent hover:underline"
            >
              Spoken confirmations in the MMTel documentation
            </Link>
          </div>
        </Card>
      )}
    </>
  );
}

function AdvancedSection({ m, set }: SectionProps) {
  return (
    <Card>
      <CardHeader
        title="Loopback addresses and timing"
        description="The TAS and easyims-mmtel talk only on this host. Change these only if something else uses the addresses."
      />
      <div className="grid gap-4 px-4 py-3 md:grid-cols-2">
        <Field
          label="TAS SIP address"
          hint="Loopback (tas.<domain> resolves to it)"
        >
          <Input
            value={m.ip}
            onChange={(e) => set((x) => void (x.ip = e.target.value))}
            className="mono"
          />
        </Field>
        <Field label="TAS SIP port">
          <Num
            value={m.port}
            min={1}
            max={65535}
            onChange={(v) => set((x) => void (x.port = v))}
            className="w-full"
          />
        </Field>
        <Field
          label="easyims-mmtel control port"
          hint="127.0.0.1; TAS decisions and Prometheus metrics"
        >
          <Num
            value={m.control_port}
            min={1024}
            max={65535}
            onChange={(v) => set((x) => void (x.control_port = v))}
            className="w-full"
          />
        </Field>
        <Field
          label="Decision timeout (ms)"
          hint="After this the call continues without services; 100–5000"
        >
          <Num
            value={m.services.decision_timeout_ms}
            min={100}
            max={5000}
            onChange={(v) =>
              set((x) => void (x.services.decision_timeout_ms = v))
            }
            className="w-full"
          />
        </Field>
      </div>
    </Card>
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
        A change to the MMTel settings alone restarts only the TAS and
        easyims-mmtel; registrations and calls stay up. Turning MMTel on or off
        also changes every subscriber's iFCs and DNS, which the HSS and the
        S-CSCF pick up at the phones' next registration.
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
        confirmTitle="Deploy the MMTel settings?"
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
    void qc.invalidateQueries({ queryKey: ["mmtel"] });
    void qc.invalidateQueries({ queryKey: ["mmtel-status"] });
    void qc.invalidateQueries({ queryKey: ["ims-site"] });
  }, [done, qc]);
  return (
    <DeployStep
      jobId={jobId}
      onBack={onBack}
      successText="Deployed: the TAS and easyims-mmtel run the new configuration."
    />
  );
}
