// Online charging (ADR-0031): the S-CSCF charges calls, and the built-in
// SMSC SMS, over Diameter Ro to the operator's OCS, or to a 5G CHF through
// EasyIMS's Ro→Nchf gateway (easyims-chfgw). Settings are saved to the IMS
// site draft and deployed like the PSTN and MMTel settings.
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useBlocker, useSearch } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  Activity,
  ChevronDown,
  ChevronRight,
  CircleDollarSign,
  ExternalLink,
  FileDiff,
  HeartPulse,
  KeyRound,
  ListChecks,
  Play,
  Plug,
  Plus,
  ReceiptText,
  RefreshCw,
  Save,
  SlidersHorizontal,
  Trash2,
  Undo2,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import {
  addPeer,
  addRoot,
  canAddPeer,
  canAddRoot,
  canon,
  chargedSummary,
  checkLabel,
  checkTone,
  chfTimeoutProblem,
  counterWarn,
  exemptError,
  fromServer,
  modeFields,
  peerStateTone,
  probeTone,
  scopeOptions,
  toBody,
  type Charging,
  type ChargingState,
  type ChargingProbeResult,
  type ChargingCounter,
} from "@/lib/charging";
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
} from "@/components/ui";
import { HistoryButton } from "@/components/history/SettingsHistory";
import { DeployStep, ReviewStep } from "@/components/config/SiteDeploy";
import { useJob } from "@/components/config/JobProgress";
import { ListEditor, SwitchRow } from "@/components/pstn/common";
import { RecordsTab } from "@/components/charging/Records";

type Site = Schemas["Site"];
type ClientState = Schemas["ChargingClientState"];
type GatewayState = Schemas["ChargingGatewayState"];

const tabs = [
  { key: "settings", title: "Settings", icon: SlidersHorizontal },
  { key: "status", title: "Status", icon: Activity },
  { key: "records", title: "Charged calls", icon: ReceiptText },
  { key: "requirements", title: "Requirements", icon: ListChecks },
  { key: "review", title: "Review", icon: FileDiff },
  { key: "deploy", title: "Deploy", icon: Play },
] as const;
type TabKey = (typeof tabs)[number]["key"];

const CHARGING_DASHBOARD = "ims-charging";

/** validateChargingSearch: /charging?tab=status (or records) opens a tab (Health links there). */
export function validateChargingSearch(s: Record<string, unknown>): {
  tab?: string;
} {
  return typeof s.tab === "string" ? { tab: s.tab } : {};
}

const int = (v: string) => {
  const n = parseInt(v, 10);
  return Number.isNaN(n) ? 0 : n;
};

/* ---------- Page ---------- */

export function ChargingPage() {
  const can = useCan();
  const writable = can("config.write");
  const qc = useQueryClient();
  const search = useSearch({ strict: false }) as { tab?: string };
  const linked = tabs.find(
    (t) => t.key === search.tab && t.key !== "review" && t.key !== "deploy",
  )?.key;
  const st = useQuery({
    queryKey: ["charging"],
    queryFn: () => unwrap(api.GET("/charging")),
  });
  const [work, setWork] = useState<Charging>();
  const [base, setBase] = useState<string>();
  // Bumped on every load, so write-only secret fields start closed again.
  const [loads, setLoads] = useState(0);
  const [tab, setTab] = useState<TabKey>(linked ?? "settings");
  const [jobId, setJobId] = useState<number>();
  const [toReview, setToReview] = useState(false);

  const load = (c: Charging) => {
    const w = fromServer(c);
    setWork(w);
    setBase(canon(w));
    setLoads((n) => n + 1);
  };
  useEffect(() => {
    if (st.data && !work) {
      load(st.data.charging);
      if (!linked && st.data.live) setTab("status");
    }
  }, [st.data, work, linked]);

  const dirty = useMemo(
    () => !!work && base !== undefined && canon(work) !== base,
    [work, base],
  );

  const save = useMutation({
    mutationFn: (c: Charging) =>
      unwrap(api.PUT("/charging", { body: toBody(c) })),
    onSuccess: (d) => {
      qc.setQueryData(["charging"], d);
      load(d.charging);
      void qc.invalidateQueries({ queryKey: ["ims-site"] });
      void qc.invalidateQueries({ queryKey: ["charging-checklist"] });
    },
  });
  const deploy = useMutation({
    mutationFn: (overwrite: string[]) =>
      unwrap(
        api.POST("/charging/deploy", {
          params: { query: overwrite.length ? { overwrite } : {} },
        }),
      ),
    onSuccess: (r) => {
      setJobId(r.job_id);
      setTab("deploy");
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
  const state: ChargingState = st.data;
  const set = (fn: (c: Charging) => void) =>
    setWork((cur) => {
      const n = structuredClone(cur!);
      fn(n);
      return n;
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
    if (ok) setTab("review");
  };

  return (
    <Page>
      <PageHeader
        icon={<CircleDollarSign className="size-4.5" />}
        title="Charging"
        description="Online charging of calls and SMS by the operator's charging system: an OCS over Diameter Ro, or a 5G CHF through EasyIMS's gateway. The charging system itself stays yours, shared with the packet core's data charging (Gy); EasyIMS never installs one. Saved to the IMS site draft; nothing is live until it is deployed."
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {state.deployed ? (
              <Badge tone="ok">deployed</Badge>
            ) : (
              <Badge>not deployed</Badge>
            )}
            {state.live ? (
              <Badge tone="accent">charging live</Badge>
            ) : (
              <Badge>charging off</Badge>
            )}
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
                onClick={() => load(state.charging)}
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
                disabled={deploy.isPending || tab === "review"}
                loading={toReview}
                onClick={() => void review()}
              >
                <Play className="size-3.5" /> Review & deploy
              </Button>
            )}
          </div>
        }
      />
      <ErrorBox error={save.error} className="mb-4" />
      {state.problems.length > 0 && tab !== "status" && (
        <Callout
          tone="warn"
          title={`The saved settings have ${state.problems.length === 1 ? "a problem" : `${state.problems.length} problems`}`}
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

      <div className="mb-4 flex justify-center">
        <Segmented<TabKey>
          value={tab}
          onChange={(k) => (k === "review" ? void review() : setTab(k))}
          options={tabs.map((t) => {
            const Icon = t.icon;
            return {
              value: t.key,
              disabled:
                (t.key === "deploy" && !jobId) ||
                (deploy.isPending && t.key !== tab) ||
                (t.key === "review" && (save.isPending || !writable)),
              label: (
                <>
                  <Icon className="size-3.5" /> {t.title}
                </>
              ),
            };
          })}
        />
      </div>

      {tab === "settings" && (
        <fieldset disabled={!writable} className="min-w-0 space-y-4">
          <SettingsTab
            c={work}
            set={set}
            state={state}
            loads={loads}
            dirty={dirty}
            saveNow={saveNow}
            writable={writable}
          />
        </fieldset>
      )}
      {tab === "status" && <StatusTab state={state} />}
      {tab === "records" && <RecordsTab />}
      {tab === "requirements" && (
        <RequirementsTab dirty={dirty} goSettings={() => setTab("settings")} />
      )}
      {tab === "review" && (
        <ReviewSection
          writable={writable}
          problems={state.problems}
          deploying={deploy.isPending}
          onDeploy={(o) => deploy.mutate(o)}
          error={deploy.error}
        />
      )}
      {tab === "deploy" && (
        <DeploySection jobId={jobId} onBack={() => void review()} />
      )}

      <Confirm
        open={blocker.status === "blocked"}
        onOpenChange={(v) => !v && blocker.reset?.()}
        title="Leave without saving?"
        confirmLabel="Discard changes"
        danger
        onConfirm={() => blocker.proceed?.()}
      >
        Your charging changes are not saved and will be lost.
      </Confirm>
    </Page>
  );
}

/* ---------- Building blocks ---------- */

type SetCharging = (fn: (c: Charging) => void) => void;

/** Section is a card whose body folds away (the advanced settings). */
function Section({
  title,
  description,
  defaultOpen = false,
  children,
}: {
  title: string;
  description?: string;
  defaultOpen?: boolean;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(defaultOpen);
  // Not a <button>: the settings fieldset disables buttons for read-only
  // users, who may still unfold a section to read it.
  return (
    <Card>
      <div
        role="button"
        tabIndex={0}
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            setOpen((o) => !o);
          }
        }}
        className={cn(
          "cursor-pointer select-none",
          "flex w-full items-start gap-2 px-4 py-2.5 text-left hover:bg-surface-2/60",
          open && "border-b border-line",
        )}
      >
        {open ? (
          <ChevronDown className="mt-0.5 size-4 shrink-0 text-fg-subtle" />
        ) : (
          <ChevronRight className="mt-0.5 size-4 shrink-0 text-fg-subtle" />
        )}
        <span className="min-w-0">
          <span className="block text-sm font-semibold text-fg">{title}</span>
          {description && (
            <span className="mt-0.5 block text-xs text-fg-muted">
              {description}
            </span>
          )}
        </span>
      </div>
      {open && children}
    </Card>
  );
}

/** SecretField is a write-only secret: "stored" with Rotate, or an input. */
function SecretField({
  label,
  hint,
  stored,
  value,
  onChange,
}: {
  label: string;
  hint: string;
  stored: boolean;
  value?: string;
  onChange: (v: string | undefined) => void;
}) {
  const [rotate, setRotate] = useState(!stored);
  return (
    <Field label={label} hint={hint}>
      {stored && !rotate ? (
        <div className="flex h-8.5 items-center gap-2">
          <Badge tone="ok">
            <KeyRound className="size-3" /> stored
          </Badge>
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => setRotate(true)}
          >
            Rotate
          </Button>
        </div>
      ) : (
        <div className="flex gap-2">
          <Input
            type="password"
            autoComplete="new-password"
            value={value ?? ""}
            placeholder={stored ? "New value" : ""}
            onChange={(e) => onChange(e.target.value)}
          />
          {stored && (
            <Button
              type="button"
              variant="ghost"
              onClick={() => {
                setRotate(false);
                onChange(undefined);
              }}
            >
              Keep stored
            </Button>
          )}
        </div>
      )}
    </Field>
  );
}

function Chips({ values, empty }: { values: string[]; empty: string }) {
  if (!values.length)
    return <p className="text-[12.5px] text-fg-subtle">{empty}</p>;
  return (
    <div className="flex flex-wrap gap-1.5">
      {values.map((v) => (
        <span
          key={v}
          className="mono rounded-md border border-line bg-surface-2 px-2 py-0.5 text-[12.5px]"
        >
          {v}
        </span>
      ))}
    </div>
  );
}

function IdentityRow({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-0.5 py-1 text-[12.5px]">
      <span className="text-fg-muted">{label}</span>
      <span className="mono">{value}</span>
    </div>
  );
}

/* ---------- Settings ---------- */

function SettingsTab({
  c,
  set,
  state,
  loads,
  dirty,
  saveNow,
  writable,
}: {
  c: Charging;
  set: SetCharging;
  state: ChargingState;
  loads: number;
  dirty: boolean;
  saveNow: () => Promise<boolean>;
  writable: boolean;
}) {
  const f = modeFields(c.mode);
  return (
    <>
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
      <Card>
        <CardHeader
          title="Online charging"
          description="The operator's charging system authorises and charges calls (and SMS) as they happen: a grant lets the call through, a refusal stops it."
          actions={
            <Switch
              checked={c.enabled}
              label="Online charging"
              onCheckedChange={(v) => set((x) => void (x.enabled = v))}
            />
          }
        />
        <div className="space-y-3 p-4">
          <div>
            <p className="mb-1.5 text-xs font-medium text-fg-muted">
              Charging server type
            </p>
            <div
              className="grid gap-2 md:grid-cols-2"
              role="radiogroup"
              aria-label="Charging server type"
            >
              <ModeTile
                checked={c.mode === "ocs"}
                onSelect={() => set((x) => void (x.mode = "ocs"))}
                title="OCS (Diameter Ro)"
                text="The S-CSCF and the SMSC talk Diameter Ro straight to your OCS (SigScale OCS, CGRateS or a commercial OCS)."
              />
              <ModeTile
                checked={c.mode === "chf"}
                onSelect={() => set((x) => void (x.mode = "chf"))}
                title="CHF (5G, Nchf)"
                text="EasyIMS runs its gateway easyims-chfgw on loopback; it turns the S-CSCF's and the SMSC's Ro into Nchf_ConvergedCharging towards your 5G CHF."
              />
            </div>
          </div>
          <p className="text-[12.5px] text-fg-muted">
            {chargedSummary(c, state)}
          </p>
        </div>
      </Card>

      {f.ocs && (
        <OCSCard
          c={c}
          set={set}
          state={state}
          dirty={dirty}
          saveNow={saveNow}
          writable={writable}
        />
      )}
      {f.chf && <CHFCard c={c} set={set} state={state} loads={loads} />}
      <ScopeCard c={c} set={set} state={state} />
      <FailureCard c={c} set={set} />
      <OutOfCreditCard c={c} set={set} state={state} />
      <TimersSection c={c} set={set} />
      <ServiceSection c={c} set={set} />
      <SigScaleSection c={c} set={set} loads={loads} />
    </>
  );
}

function ModeTile({
  checked,
  onSelect,
  title,
  text,
}: {
  checked: boolean;
  onSelect: () => void;
  title: string;
  text: string;
}) {
  return (
    <label
      className={cn(
        "flex cursor-pointer gap-3 rounded-md border px-3 py-2 text-sm",
        checked ? "border-accent/40 bg-accent-soft" : "border-line hover:bg-surface-2",
      )}
    >
      <input
        type="radio"
        name="charging-mode"
        className="mt-1"
        checked={checked}
        onChange={onSelect}
      />
      <span>
        <span className="font-medium">{title}</span>
        <span className="block text-[12.5px] text-fg-muted">{text}</span>
      </span>
    </label>
  );
}

/* ----- OCS ----- */

function OCSCard({
  c,
  set,
  state,
  dirty,
  saveNow,
  writable,
}: {
  c: Charging;
  set: SetCharging;
  state: ChargingState;
  dirty: boolean;
  saveNow: () => Promise<boolean>;
  writable: boolean;
}) {
  const addresses = state.addresses.filter(
    (a) =>
      !a.address.startsWith("127.") &&
      a.address !== "::1" &&
      !a.address.toLowerCase().startsWith("fe80"),
  );
  const probe = useMutation({
    mutationFn: async () => {
      if (!(await saveNow())) throw new Error("Saving failed: see above.");
      return unwrap(api.POST("/charging/probe"));
    },
  });
  return (
    <Card>
      <CardHeader
        title="OCS"
        description="The OCS, and optionally a backup; the first is preferred. A call stays on the OCS that holds its reservation."
        actions={
          canAddPeer(c) && (
            <Button
              size="sm"
              variant="outline"
              onClick={() => set((x) => Object.assign(x, addPeer(x)))}
            >
              <Plus className="size-3.5" />{" "}
              {c.ocs.peers.length ? "Add backup OCS" : "Add OCS"}
            </Button>
          )
        }
      />
      <div className="space-y-4 p-4">
        {c.ocs.peers.length === 0 && (
          <p className="text-[13px] text-fg-muted">
            No OCS yet: add its Diameter identity, address and port.
          </p>
        )}
        {c.ocs.peers.map((p, i) => (
          <div key={i} className="rounded-md border border-line p-3">
            <div className="mb-2 flex items-center justify-between">
              <p className="label-caps">
                {i === 0 ? "OCS (preferred)" : "Backup OCS"}
              </p>
              <Button
                type="button"
                size="icon"
                variant="ghost"
                className="size-7 hover:text-err"
                aria-label={`Remove OCS ${i + 1}`}
                title="Remove"
                onClick={() => set((x) => void x.ocs.peers.splice(i, 1))}
              >
                <Trash2 className="size-4" />
              </Button>
            </div>
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-[2fr_1.4fr_0.8fr_0.8fr_0.8fr]">
              <Field
                label="Diameter identity"
                hint="The OCS's Origin-Host, a host name"
              >
                <Input
                  className="mono"
                  value={p.host}
                  placeholder="ocs.example.net"
                  onChange={(e) =>
                    set((x) => void (x.ocs.peers[i].host = e.target.value.trim()))
                  }
                />
              </Field>
              <Field label="Address" hint="The OCS's IP address">
                <Input
                  className="mono"
                  value={p.ip}
                  placeholder="192.0.2.10"
                  onChange={(e) =>
                    set((x) => void (x.ocs.peers[i].ip = e.target.value.trim()))
                  }
                />
              </Field>
              <Field label="Port" hint="3868 by default">
                <Input
                  type="number"
                  min={1}
                  max={65535}
                  value={p.port}
                  onChange={(e) =>
                    set((x) => void (x.ocs.peers[i].port = int(e.target.value)))
                  }
                />
              </Field>
              <Field label="Transport" hint="SCTP: S-CSCF only">
                <Select
                  value={p.transport}
                  onChange={(e) =>
                    set(
                      (x) =>
                        void (x.ocs.peers[i].transport = e.target
                          .value as typeof p.transport),
                    )
                  }
                >
                  <option value="tcp">TCP</option>
                  <option value="sctp">SCTP</option>
                </Select>
              </Field>
              <Field label="Metric" hint="Lowest wins">
                <Input
                  type="number"
                  min={1}
                  max={1000}
                  value={p.metric}
                  onChange={(e) =>
                    set((x) => void (x.ocs.peers[i].metric = int(e.target.value)))
                  }
                />
              </Field>
            </div>
          </div>
        ))}
        <p className="text-xs text-fg-subtle">
          Metric: the connected OCS with the lowest metric gets new sessions;
          equal metrics share them. SCTP works for the S-CSCF only; the SMSC
          always connects over TCP.
        </p>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field
            label="OCS realm"
            hint="The OCS's Diameter realm (Destination-Realm of every CCR); blank: the EPC realm. It can't be the IMS domain, the HSS's realm."
          >
            <Input
              className="mono"
              value={c.ocs.realm}
              placeholder={state.epc_realm}
              onChange={(e) =>
                set((x) => void (x.ocs.realm = e.target.value.trim()))
              }
            />
          </Field>
          <Field
            label="Source address"
            hint="Address the S-CSCF and the SMSC connect to the OCS from, and announce in their CER; the OCS must list it as a Diameter client."
          >
            <Select
              value={c.ocs.source_ip ?? ""}
              onChange={(e) =>
                set((x) => void (x.ocs.source_ip = e.target.value))
              }
            >
              <option value="">Automatic (the host's routing picks)</option>
              {addresses.map((a) => (
                <option key={a.address} value={a.address}>
                  {a.address} ({a.interface})
                </option>
              ))}
              {c.ocs.source_ip &&
                !addresses.some((a) => a.address === c.ocs.source_ip) && (
                  <option value={c.ocs.source_ip}>
                    {c.ocs.source_ip} (not on this host)
                  </option>
                )}
            </Select>
          </Field>
        </div>
        <div className="rounded-md border border-line bg-surface-2/50 px-3 py-2">
          <p className="mb-1 text-xs font-medium text-fg-muted">
            What the OCS sees (enter these in its client table)
          </p>
          <IdentityRow label="S-CSCF (calls)" value={state.scscf_host} />
          <IdentityRow label="SMSC (SMS)" value={state.smsc_host} />
          <IdentityRow label="Origin-Realm" value={state.domain} />
          <IdentityRow
            label="Source address"
            value={c.ocs.source_ip || "the host's routing picks it"}
          />
        </div>
        <div className="flex flex-wrap items-center gap-3">
          {writable && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              loading={probe.isPending}
              disabled={c.ocs.peers.length === 0}
              onClick={() => probe.mutate()}
            >
              <Plug className="size-3.5" /> Test connection
            </Button>
          )}
          <span className="text-xs text-fg-subtle">
            Connects to each saved OCS from the source address, sends a
            capabilities exchange (CER) and reports the answer. Changes
            nothing.{dirty && " Your changes are saved first."}
          </span>
        </div>
        <ErrorBox error={probe.error} />
        {probe.data && <ProbeResults results={probe.data.results} />}
      </div>
    </Card>
  );
}

function ProbeResults({ results }: { results: ChargingProbeResult[] }) {
  if (!results.length)
    return <p className="text-[13px] text-fg-muted">No OCS to test.</p>;
  return (
    <div className="space-y-2">
      {results.map((r) => {
        const tone = probeTone(r);
        return (
          <div
            key={r.peer}
            className={cn(
              "rounded-md border px-3 py-2 text-[13px]",
              tone === "ok"
                ? "border-ok/40 bg-ok-soft"
                : tone === "warn"
                  ? "border-warn/40 bg-warn-soft"
                  : "border-err/40 bg-err-soft",
            )}
          >
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <Dot tone={tone} />
              <span className="mono font-medium">{r.peer}</span>
              <span className="mono text-fg-muted">
                {r.address}:{r.port}
              </span>
              {r.result_code > 0 && (
                <Badge tone={r.result_code === 2001 ? "ok" : "err"}>
                  {r.result_code} {r.result_name}
                </Badge>
              )}
              {r.connected && (
                <span className="text-[12px] text-fg-muted tabular-nums">
                  {r.latency_ms} ms
                </span>
              )}
            </div>
            <p className="mt-1">{r.message}</p>
            {r.source && (
              <p className="mt-0.5 text-[12px] text-fg-muted">
                Connected from <span className="mono">{r.source}</span>: the
                address the OCS must list as a Diameter client.
              </p>
            )}
            {(r.origin_host || r.product) && (
              <p className="mt-0.5 text-[12px] text-fg-muted">
                The peer announced{" "}
                {r.origin_host && (
                  <span className="mono">
                    {r.origin_host}
                    {r.origin_realm && ` (realm ${r.origin_realm})`}
                  </span>
                )}
                {r.product && <> · {r.product}</>}
                {r.result_code === 2001 && (r.ro ? " · Ro" : " · no Ro")}
              </p>
            )}
          </div>
        );
      })}
    </div>
  );
}

/* ----- CHF ----- */

function CHFCard({
  c,
  set,
  state,
  loads,
}: {
  c: Charging;
  set: SetCharging;
  state: ChargingState;
  loads: number;
}) {
  const h = c.chf;
  const timeout = chfTimeoutProblem(c);
  return (
    <>
      <Card>
        <CardHeader
          title="CHF"
          description="The 5G CHF's apiRoot, and optionally a backup's; the first is preferred. easyims-chfgw sends Nchf_ConvergedCharging requests to it."
          actions={
            canAddRoot(c) && (
              <Button
                size="sm"
                variant="outline"
                onClick={() => set((x) => Object.assign(x, addRoot(x)))}
              >
                <Plus className="size-3.5" />{" "}
                {h.api_roots.length ? "Add backup CHF" : "Add CHF"}
              </Button>
            )
          }
        />
        <div className="space-y-4 p-4">
          {h.api_roots.length === 0 && !h.nrf.enabled && (
            <p className="text-[13px] text-fg-muted">
              No CHF yet: add its apiRoot, or turn NRF discovery on.
            </p>
          )}
          {h.api_roots.map((r, i) => (
            <Field
              key={i}
              label={i === 0 ? "CHF apiRoot (preferred)" : "Backup CHF apiRoot"}
              hint={
                i === 0
                  ? "Scheme, host, port and optional prefix, such as https://chf.5gc.mnc001.mcc001.3gppnetwork.org"
                  : undefined
              }
            >
              <div className="flex gap-2">
                <Input
                  className="mono"
                  value={r}
                  placeholder="https://chf.5gc.mnc001.mcc001.3gppnetwork.org"
                  onChange={(e) =>
                    set((x) => void (x.chf.api_roots[i] = e.target.value.trim()))
                  }
                />
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  className="size-8.5 hover:text-err"
                  aria-label={`Remove CHF ${i + 1}`}
                  title="Remove"
                  onClick={() => set((x) => void x.chf.api_roots.splice(i, 1))}
                >
                  <Trash2 className="size-4" />
                </Button>
              </div>
            </Field>
          ))}
          <SwitchRow
            checked={h.nrf.enabled}
            onChange={(v) => set((x) => void (x.chf.nrf.enabled = v))}
            title="Find the CHF through an NRF"
            hint="Nnrf_NFDiscovery; the apiRoots above are the fallback."
          />
          {h.nrf.enabled && (
            <Field
              label="NRF apiRoot"
              hint="Such as https://nrf.5gc.mnc001.mcc001.3gppnetwork.org"
            >
              <Input
                className="mono"
                value={h.nrf.uri ?? ""}
                placeholder="https://nrf.5gc.mnc001.mcc001.3gppnetwork.org"
                onChange={(e) =>
                  set((x) => void (x.chf.nrf.uri = e.target.value.trim()))
                }
              />
            </Field>
          )}
          <div className="grid gap-4 sm:grid-cols-2">
            <Field
              label="HTTP version"
              hint="auto: HTTP/2 (over TLS for https, prior knowledge for http); http1 for CHFs without HTTP/2."
            >
              <Select
                value={h.protocol}
                onChange={(e) =>
                  set(
                    (x) =>
                      void (x.chf.protocol = e.target
                        .value as typeof h.protocol),
                  )
                }
              >
                <option value="auto">auto</option>
                <option value="h2">h2 (HTTP/2 over TLS)</option>
                <option value="h2c">h2c (HTTP/2 without TLS)</option>
                <option value="http1">http1 (HTTP/1.1)</option>
              </Select>
            </Field>
            <Field
              label="Request timeout (ms)"
              hint="How long one Nchf request may take before the backup CHF is tried; 200–10000."
              error={timeout}
            >
              <Input
                type="number"
                min={200}
                max={10000}
                value={h.timeout_ms}
                aria-invalid={!!timeout || undefined}
                onChange={(e) =>
                  set((x) => void (x.chf.timeout_ms = int(e.target.value)))
                }
              />
            </Field>
            <Field
              label="CHF dialect"
              hint="standard: TS 32.291. sigscale: SigScale CHF 1.0, whose requests use the singular unit names, carry SMS units as requested rather than used, and report used units without a serviceId. free5gc: free5GC's CHF 1.2, which knows subscribers only by IMSI (the gateway looks it up in the HSS from the MSISDN), rates volume only (one unit per second or SMS), grants only on an Update after the Create, never refuses for credit (an empty grant is taken as out of credit) and rates no one-time events (an SMS is charged as a short session); NRF discovery asks as an AF."
            >
              <Select
                value={h.dialect}
                onChange={(e) =>
                  set(
                    (x) =>
                      void (x.chf.dialect = e.target.value as typeof h.dialect),
                  )
                }
              >
                <option value="standard">standard (TS 32.291)</option>
                <option value="sigscale">sigscale (SigScale CHF 1.0)</option>
                <option value="free5gc">free5gc (free5GC CHF 1.2)</option>
              </Select>
            </Field>
            <Field
              label="TLS server name"
              hint="Name checked in the CHF's TLS certificate when it isn't the apiRoot's host; blank: the host."
            >
              <Input
                className="mono"
                value={h.server_name ?? ""}
                onChange={(e) =>
                  set((x) => void (x.chf.server_name = e.target.value.trim()))
                }
              />
            </Field>
            <div className="sm:col-span-2">
              <Field
                label="CA certificate"
                hint="PEM certificate(s) of the CA that signed the CHF's and the NRF's TLS certificates; when set, only this CA is trusted. Blank trusts the host's CA store."
              >
                <Textarea
                  className="mono min-h-24 text-[12px]"
                  value={h.ca_cert ?? ""}
                  placeholder="-----BEGIN CERTIFICATE-----"
                  spellCheck={false}
                  onChange={(e) =>
                    set((x) => void (x.chf.ca_cert = e.target.value))
                  }
                />
              </Field>
            </div>
          </div>
        </div>
      </Card>

      <Card>
        <CardHeader
          title="OAuth2"
          description="Client credentials for Nchf (TS 33.501): the gateway gets an access token before calling the CHF."
          actions={
            <Switch
              checked={h.oauth2.enabled}
              label="OAuth2"
              onCheckedChange={(v) => set((x) => void (x.chf.oauth2.enabled = v))}
            />
          }
        />
        {h.oauth2.enabled ? (
          <div className="grid gap-4 p-4 sm:grid-cols-2">
            <Field
              label="Token endpoint"
              hint="Such as https://nrf.5gc.mnc001.mcc001.3gppnetwork.org/oauth2/token"
            >
              <Input
                className="mono"
                value={h.oauth2.token_url ?? ""}
                onChange={(e) =>
                  set((x) => void (x.chf.oauth2.token_url = e.target.value.trim()))
                }
              />
            </Field>
            <Field
              label="Scope"
              hint="Scope requested; default nchf-convergedcharging."
            >
              <Input
                className="mono"
                value={h.oauth2.scope ?? ""}
                placeholder="nchf-convergedcharging"
                onChange={(e) =>
                  set((x) => void (x.chf.oauth2.scope = e.target.value.trim()))
                }
              />
            </Field>
            <Field label="Client id" hint="The gateway's OAuth2 client id.">
              <Input
                className="mono"
                value={h.oauth2.client_id ?? ""}
                onChange={(e) =>
                  set((x) => void (x.chf.oauth2.client_id = e.target.value.trim()))
                }
              />
            </Field>
            <SecretField
              key={`oauth-${loads}`}
              label="Client secret"
              hint="Write-only: stored encrypted and never shown again."
              stored={!!h.oauth2.has_client_secret}
              value={h.oauth2.client_secret}
              onChange={(v) =>
                set((x) => {
                  if (v === undefined) delete x.chf.oauth2.client_secret;
                  else x.chf.oauth2.client_secret = v;
                })
              }
            />
          </div>
        ) : (
          <p className="px-4 py-3 text-[13px] text-fg-muted">
            Off: the gateway calls the CHF without a token.
          </p>
        )}
      </Card>

      <Section
        title="Gateway (easyims-chfgw)"
        description="The gateway's own identity and listeners. The defaults are fine."
      >
        <div className="grid gap-4 p-4 sm:grid-cols-2">
          <Field
            label="NF instance id"
            hint="The gateway's NF instance id, sent in nfConsumerIdentification and token requests; blank: the UUID EasyIMS generates once."
          >
            <Input
              className="mono"
              value={h.nf_instance_id}
              placeholder={state.nf_instance_id}
              onChange={(e) =>
                set((x) => void (x.chf.nf_instance_id = e.target.value.trim()))
              }
            />
          </Field>
          <Field
            label="Log level"
            hint="How much the gateway writes to its log."
          >
            <Select
              value={h.log_level}
              onChange={(e) =>
                set(
                  (x) =>
                    void (x.chf.log_level = e.target.value as typeof h.log_level),
                )
              }
            >
              <option value="debug">debug</option>
              <option value="info">info</option>
              <option value="warn">warn</option>
              <option value="error">error</option>
            </Select>
          </Field>
          <Field
            label="Diameter address"
            hint="Loopback address of the gateway's Diameter listener; the S-CSCF and the SMSC connect to it."
          >
            <Input
              className="mono"
              value={h.gateway_ip}
              onChange={(e) =>
                set((x) => void (x.chf.gateway_ip = e.target.value.trim()))
              }
            />
          </Field>
          <Field label="Diameter port" hint="Port of the gateway's Diameter listener.">
            <Input
              type="number"
              min={1}
              max={65535}
              value={h.gateway_port}
              onChange={(e) =>
                set((x) => void (x.chf.gateway_port = int(e.target.value)))
              }
            />
          </Field>
          <Field
            label="Status port"
            hint="Port of the gateway's status and metrics on 127.0.0.1; 1024–65535."
          >
            <Input
              type="number"
              min={1024}
              max={65535}
              value={h.status_port}
              onChange={(e) =>
                set((x) => void (x.chf.status_port = int(e.target.value)))
              }
            />
          </Field>
          <div className="rounded-md border border-line bg-surface-2/50 px-3 py-2 sm:col-span-2">
            <IdentityRow label="Gateway Diameter identity" value={state.gateway_host} />
            <IdentityRow label="Gateway realm" value={state.gateway_realm} />
          </div>
        </div>
      </Section>
    </>
  );
}

/* ----- Scope ----- */

const scopeText: Record<
  ReturnType<typeof scopeOptions>[number]["key"],
  { title: string; hint: string }
> = {
  originating: {
    title: "Calls subscribers make",
    hint: "Charge the caller for calls they make (CCR, originating).",
  },
  terminating: {
    title: "Calls subscribers receive",
    hint: "Also charge the called subscriber for calls they receive (CCR, terminating).",
  },
  forwarding: {
    title: "Forwarded legs",
    hint: "Charge a forwarded call's onward leg to the subscriber who forwarded it; off leaves forwarded legs uncharged.",
  },
  conference: {
    title: "Conference dial-outs",
    hint: "Charge the conference focus's dial-outs to the conference's creator; off leaves them uncharged.",
  },
  sms: {
    title: "SMS",
    hint: "Charge SMS the subscribers send: the built-in SMSC asks the charging system (an event charge) for each accepted message.",
  },
};

function ScopeCard({
  c,
  set,
  state,
}: {
  c: Charging;
  set: SetCharging;
  state: ChargingState;
}) {
  return (
    <Card>
      <CardHeader
        title="What is charged"
        description="Emergency calls, urn:service:sos and the emergency routing test number are never charged."
      />
      <div className="space-y-1 px-4 py-3">
        {scopeOptions(state).map((o) => (
          <SwitchRow
            key={o.key}
            checked={c.scope[o.key] && !o.unavailable}
            disabled={!!o.unavailable}
            onChange={(v) => set((x) => void (x.scope[o.key] = v))}
            title={scopeText[o.key].title}
            hint={
              o.unavailable ? (
                <>
                  {scopeText[o.key].hint}{" "}
                  <span className="text-warn">{o.unavailable}</span>
                </>
              ) : (
                scopeText[o.key].hint
              )
            }
          />
        ))}
      </div>
      <div className="space-y-4 border-t border-line px-4 py-3">
        <SwitchRow
          checked={c.scope.exempt_short_codes}
          onChange={(v) => set((x) => void (x.scope.exempt_short_codes = v))}
          title="Never charge short codes"
          hint="Calls to * and # codes and to the PSTN gateway's short codes."
        />
        {c.scope.exempt_short_codes && (
          <Field
            label="Exempt short codes"
            hint="The PSTN gateway's short codes that are on (aliases call a real number and are charged)."
          >
            <Chips
              values={state.short_codes}
              empty="The PSTN gateway has no short codes on."
            />
          </Field>
        )}
        <Field
          label="Always exempt"
          hint="Emergency numbers and the emergency routing test number: never charged, whatever the settings say."
        >
          <Chips values={state.fixed_exempt} empty="None configured." />
        </Field>
        <Field
          label="More exempt numbers"
          hint="Numbers that are never charged (voicemail, service numbers), as dialled: digits, optionally with + or a leading * or #."
        >
          <ListEditor
            values={c.scope.exempt}
            onChange={(v) => set((x) => void (x.scope.exempt = v))}
            placeholder="*86"
            check={exemptError}
            clean={(v) => v.replace(/\s+/g, "")}
          />
        </Field>
      </div>
    </Card>
  );
}

/* ----- Failure policy ----- */

function FailureCard({ c, set }: { c: Charging; set: SetCharging }) {
  const fl = c.failure;
  return (
    <Card>
      <CardHeader
        title="Failure policy"
        description="When the charging system can't be reached: no answer within Tx, no connected peer, or a Diameter protocol error (3xxx). Refusals by the charging system (out of credit, unknown subscriber) always stop the call."
      />
      <div className="grid gap-4 p-4 sm:grid-cols-2">
        <Field
          label="At call setup"
          hint="Continue: the call goes through uncharged, capped and counted. Reject: the call is refused with the code below."
        >
          <Select
            value={fl.setup}
            onChange={(e) =>
              set((x) => void (x.failure.setup = e.target.value as typeof fl.setup))
            }
          >
            <option value="continue">Continue uncharged</option>
            <option value="reject">Reject the call</option>
          </Select>
        </Field>
        <Field
          label="During a call"
          hint="A CCR-Update gets no answer. Continue: uncharged up to the cap. Terminate: the call ends when its reservation runs out."
        >
          <Select
            value={fl.mid_call}
            onChange={(e) =>
              set(
                (x) =>
                  void (x.failure.mid_call = e.target.value as typeof fl.mid_call),
              )
            }
          >
            <option value="continue">Continue uncharged</option>
            <option value="terminate">End the call</option>
          </Select>
        </Field>
        <Field
          label="Longest uncharged call (minutes)"
          hint="An uncharged call is ended after this long; 1–1440."
        >
          <Input
            type="number"
            min={1}
            max={1440}
            value={fl.cap_minutes}
            onChange={(e) =>
              set((x) => void (x.failure.cap_minutes = int(e.target.value)))
            }
          />
        </Field>
        <Field
          label="Rejection code"
          hint="SIP response when a call is rejected because the charging system can't be reached."
        >
          <Select
            value={fl.reject_code}
            onChange={(e) =>
              set(
                (x) =>
                  void (x.failure.reject_code = int(
                    e.target.value,
                  ) as typeof fl.reject_code),
              )
            }
          >
            <option value={500}>500 Server Internal Error</option>
            <option value={480}>480 Temporarily Unavailable</option>
            <option value={403}>403 Forbidden</option>
          </Select>
        </Field>
      </div>
    </Card>
  );
}

/* ----- Out of credit ----- */

function OutOfCreditCard({
  c,
  set,
  state,
}: {
  c: Charging;
  set: SetCharging;
  state: ChargingState;
}) {
  const o = c.out_of_credit;
  return (
    <Card>
      <CardHeader
        title="Out of credit"
        description="What a subscriber hears when the charging system says the credit is used up: an announcement and a refusal at call setup, a warning tone before a call is cut."
      />
      <div className="space-y-4 p-4">
        <SwitchRow
          checked={o.announce && state.announce_available}
          disabled={!state.announce_available}
          onChange={(v) => set((x) => void (x.out_of_credit.announce = v))}
          title="Play an announcement before refusing a call"
          hint={
            state.announce_available ? (
              "Played as early media by the PSTN gateway when the charging system answers 4012 (credit limit reached)."
            ) : (
              <>
                Played as early media by the PSTN gateway.{" "}
                <span className="text-warn">
                  Needs the PSTN gateway: turn it on on the PSTN Breakout page.
                </span>
              </>
            )
          }
        />
        <div className="grid gap-4 sm:grid-cols-2">
          <Field
            label="Announcement"
            hint="Asterisk sound file(s) to play, without extension, joined with &."
          >
            <Input
              className="mono"
              value={o.prompt}
              disabled={!o.announce || !state.announce_available}
              onChange={(e) =>
                set((x) => void (x.out_of_credit.prompt = e.target.value.trim()))
              }
            />
          </Field>
          <Field
            label="Response code"
            hint="SIP response for a call refused for lack of credit."
          >
            <Select
              value={o.response_code}
              onChange={(e) =>
                set(
                  (x) =>
                    void (x.out_of_credit.response_code = int(
                      e.target.value,
                    ) as typeof o.response_code),
                )
              }
            >
              <option value={402}>402 Payment Required</option>
              <option value={403}>403 Forbidden</option>
              <option value={480}>480 Temporarily Unavailable</option>
              <option value={486}>486 Busy Here</option>
            </Select>
          </Field>
        </div>
        <SwitchRow
          checked={o.warning}
          onChange={(v) => set((x) => void (x.out_of_credit.warning = v))}
          title="Play a warning tone before a call is ended for lack of credit"
          hint="The media relay (rtpengine) plays it to the caller; then the S-CSCF ends the call with a BYE."
        />
        <div className="grid gap-4 sm:grid-cols-2">
          <Field
            label="Tone before the cut-off (seconds)"
            hint="1–300."
          >
            <Input
              type="number"
              min={1}
              max={300}
              value={o.warning_secs}
              disabled={!o.warning}
              onChange={(e) =>
                set((x) => void (x.out_of_credit.warning_secs = int(e.target.value)))
              }
            />
          </Field>
          <Field
            label="Tone file"
            hint="Absolute path of the WAV file the media relay plays."
          >
            <Input
              className="mono"
              value={o.tone_file}
              disabled={!o.warning}
              onChange={(e) =>
                set((x) => void (x.out_of_credit.tone_file = e.target.value.trim()))
              }
            />
          </Field>
        </div>
        <p className="text-xs text-fg-subtle">
          Replace the audio by putting your own sound files on the host and
          naming them here: Asterisk sound names for the announcement, a WAV
          file for the tone.{" "}
          <Link
            to="/docs/$section/$slug"
            params={{ section: "ims", slug: "charging" }}
            hash="replacing-the-audio"
            className="text-accent hover:underline"
          >
            How
          </Link>
        </p>
      </div>
    </Card>
  );
}

/* ----- Advanced ----- */

function TimersSection({ c, set }: { c: Charging; set: SetCharging }) {
  const t = c.timers;
  const field = (
    k: keyof Charging["timers"],
    label: string,
    hint: string,
    min: number,
    max: number,
  ) => (
    <Field label={label} hint={hint}>
      <Input
        type="number"
        min={min}
        max={max}
        value={t[k]}
        onChange={(e) => set((x) => void (x.timers[k] = int(e.target.value)))}
      />
    </Field>
  );
  return (
    <Section
      title="Timers"
      description="How much time is reserved per request and how long the S-CSCF waits. The defaults suit most charging systems."
    >
      <div className="grid gap-4 p-4 sm:grid-cols-2">
        {field(
          "reservation_secs",
          "Initial reservation (seconds)",
          "Seconds requested at call setup (CCR-Initial); the charging system may grant more (SigScale grants at least 60).",
          1,
          3600,
        )}
        {field(
          "update_secs",
          "Update reservation (seconds)",
          "Seconds requested in each CCR-Update.",
          1,
          3600,
        )}
        {field(
          "early_secs",
          "Update early by (seconds)",
          "Send each CCR-Update this many seconds before the granted time ends; less than the update reservation.",
          1,
          3599,
        )}
        {field(
          "validity_secs",
          "Ro session lifetime (seconds)",
          "Lifetime of an Ro session in the S-CSCF's Diameter stack; a longer call is still charged, its updates renew the session. 60–86400.",
          60,
          86400,
        )}
        {field(
          "tx_secs",
          "Wait for an answer, Tx (seconds)",
          "Seconds the S-CSCF waits for a CCA. 1–30.",
          1,
          30,
        )}
        <Callout tone="warn" title="Tx is shared with the HSS">
          The S-CSCF's Diameter stack has one wait time for every request: its
          Cx requests to the HSS (registrations, call routing) wait this long
          too.
        </Callout>
      </div>
    </Section>
  );
}

function ServiceSection({ c, set }: { c: Charging; set: SetCharging }) {
  const v = c.service;
  const numField = (
    k: "voice_service_id" | "voice_rating_group" | "video_service_id" | "video_rating_group",
    label: string,
    hint: string,
  ) => (
    <Field label={label} hint={hint}>
      <Input
        type="number"
        min={0}
        value={v[k]}
        onChange={(e) => set((x) => void (x.service[k] = int(e.target.value)))}
      />
    </Field>
  );
  return (
    <Section
      title="Identity and service identifiers"
      description="Who is charged and what the charging system rates on. Match these to the charging system's products and tariffs."
    >
      <div className="grid gap-4 p-4 sm:grid-cols-2">
        <Field
          label="Subscriber identity"
          hint="Sent as Subscription-Id. MSISDN sends the number as E.164 digits, what the packet core's Gy sends, so one account serves data, voice and SMS; SIP URI sends the identity the call carries."
        >
          <Select
            value={c.identity}
            onChange={(e) =>
              set((x) => void (x.identity = e.target.value as typeof c.identity))
            }
          >
            <option value="msisdn">MSISDN (E.164 digits)</option>
            <option value="sip">SIP URI</option>
          </Select>
        </Field>
        <Field
          label="SMS Service-Context-Id"
          hint="Service-Context-Id of SMS (TS 32.274); must end in 32274@3gpp.org."
        >
          <Input
            className="mono"
            value={v.sms_context_id}
            onChange={(e) =>
              set((x) => void (x.service.sms_context_id = e.target.value.trim()))
            }
          />
        </Field>
        <Field
          label="Voice context: first part"
          hint="<ext>.<MNC>.<MCC>.<release>.32260@3gpp.org; letters, digits and -."
        >
          <Input
            className="mono"
            value={v.context_ext}
            onChange={(e) =>
              set((x) => void (x.service.context_ext = e.target.value.trim()))
            }
          />
        </Field>
        <Field
          label="Voice context: release"
          hint="3GPP release part of the voice Service-Context-Id."
        >
          <Input
            className="mono"
            value={v.context_release}
            onChange={(e) =>
              set((x) => void (x.service.context_release = e.target.value.trim()))
            }
          />
        </Field>
        <p className="text-xs text-fg-subtle sm:col-span-2">
          Voice calls carry{" "}
          <span className="mono">
            {v.context_ext}.MNC.MCC.{v.context_release}.32260@3gpp.org
          </span>{" "}
          (MNC and MCC are the network's).
        </p>
        {numField("voice_service_id", "Voice Service-Identifier", "Service-Identifier of voice calls.")}
        {numField("voice_rating_group", "Voice Rating-Group", "Rating-Group of voice calls.")}
        {numField("video_service_id", "Video Service-Identifier", "Service-Identifier of video calls.")}
        {numField("video_rating_group", "Video Rating-Group", "Rating-Group of video calls.")}
      </div>
    </Section>
  );
}

function SigScaleSection({
  c,
  set,
  loads,
}: {
  c: Charging;
  set: SetCharging;
  loads: number;
}) {
  const s = c.sigscale;
  return (
    <Section
      title="SigScale OCS API (optional)"
      description="Read-only access to a SigScale OCS's REST API, used only to tick off the Requirements checklist: the client entry, the subscribers and their credit. EasyIMS never changes the OCS."
      defaultOpen={!!s.url}
    >
      <div className="grid gap-4 p-4 sm:grid-cols-2">
        <div className="sm:col-span-2">
          <Field
            label="API address"
            hint="SigScale's REST and web address, such as http://192.0.2.10:8080; blank skips the automatic checks."
          >
            <Input
              className="mono"
              value={s.url ?? ""}
              placeholder="http://192.0.2.10:8080"
              onChange={(e) =>
                set((x) => void (x.sigscale.url = e.target.value.trim()))
              }
            />
          </Field>
        </div>
        <Field label="User name" hint="A SigScale user that can read.">
          <Input
            value={s.username ?? ""}
            autoComplete="off"
            onChange={(e) =>
              set((x) => void (x.sigscale.username = e.target.value.trim()))
            }
          />
        </Field>
        <SecretField
          key={`sigscale-${loads}`}
          label="Password"
          hint="Write-only: stored encrypted and never shown again."
          stored={!!s.has_password}
          value={s.password}
          onChange={(v) =>
            set((x) => {
              if (v === undefined) delete x.sigscale.password;
              else x.sigscale.password = v;
            })
          }
        />
      </div>
    </Section>
  );
}

/* ---------- Status ---------- */

function GrafanaLink() {
  const can = useCan();
  const q = useQuery({
    queryKey: ["observability"],
    queryFn: () => unwrap(api.GET("/observability")),
    enabled: can("services.read"),
    staleTime: 60_000,
  });
  if (!q.data?.enabled || !q.data.status?.grafana.up) return null;
  const board = q.data.dashboards.find((b) => b.uid === CHARGING_DASHBOARD) ?? {
    url: `/grafana/d/${CHARGING_DASHBOARD}`,
    title: "EasyIMS – Charging",
    description: "Charged calls, CCRs, refusals and the charging peers over time",
  };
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

function StatusTab({ state }: { state: ChargingState }) {
  const q = useQuery({
    queryKey: ["charging-status"],
    queryFn: () => unwrap(api.GET("/charging/status")),
    refetchInterval: 10_000,
  });
  const s = q.data;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="Live state"
          description={
            s
              ? `Read from the S-CSCF${s.sms ? ", the SMSC" : ""}${s.gateway ? " and easyims-chfgw" : ""} ${fmtRelative(s.checked_at)}; refreshed every 10 seconds.`
              : "Read from the S-CSCF, the SMSC and the gateway every 10 seconds."
          }
          actions={
            <>
              <Button
                size="sm"
                variant="ghost"
                onClick={() => void q.refetch()}
                loading={q.isFetching}
              >
                <RefreshCw className="size-3.5" /> Refresh
              </Button>
              <Link
                to="/health"
                className="inline-flex h-7 items-center justify-center gap-1.5 rounded-md border border-line bg-surface px-2.5 text-xs font-medium whitespace-nowrap text-fg shadow-xs transition-colors hover:bg-surface-3"
              >
                <HeartPulse className="size-3.5" /> Health
              </Link>
              <GrafanaLink />
            </>
          }
        />
        <div className="px-4 py-3 text-[13px]">
          {!s ? (
            q.error ? (
              <ErrorBox error={q.error} />
            ) : (
              <span className="inline-flex items-center gap-2 text-fg-muted">
                <Spinner /> Asking the charging clients…
              </span>
            )
          ) : !s.deployed ? (
            <p className="text-fg-muted">
              Online charging is off in the deployed configuration: calls and
              SMS aren't charged.
              {state.charging.enabled &&
                " It is on in the saved settings: deploy them to start charging."}
            </p>
          ) : (
            <p>
              Charging through{" "}
              {s.mode === "chf" ? (
                <>a 5G CHF, by way of easyims-chfgw</>
              ) : (
                <>an OCS over Diameter Ro</>
              )}
              .
            </p>
          )}
        </div>
      </Card>

      {s && s.problems.length > 0 && (
        <Callout
          tone="warn"
          title={s.problems.length === 1 ? "Needs attention" : `${s.problems.length} things need attention`}
        >
          <ul className="list-disc space-y-0.5 pl-5">
            {s.problems.map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>
        </Callout>
      )}

      {s?.deployed && (
        <>
          <ClientCard
            title="Calls: the S-CSCF"
            identity={state.scscf_host}
            c={s.calls}
          />
          {s.sms && (
            <ClientCard
              title="SMS: the SMSC"
              identity={state.smsc_host}
              c={s.sms}
            />
          )}
          {s.gateway && <GatewayCard g={s.gateway} host={state.gateway_host} />}
        </>
      )}
    </div>
  );
}

function Counters({ counters }: { counters: ChargingCounter[] }) {
  if (!counters.length) return null;
  return (
    <div className="grid grid-cols-2 gap-px border-t border-line bg-line md:grid-cols-4">
      {counters.map((k) => (
        <div key={k.key} className="bg-surface px-4 py-3" title={k.key}>
          <div className="text-[11.5px] text-fg-muted">{k.label}</div>
          <div
            className={cn(
              "mt-0.5 text-[15px] font-semibold tabular-nums",
              counterWarn(k) && "text-warn",
            )}
          >
            {k.value.toLocaleString()}
          </div>
        </div>
      ))}
      {/* Fill the last row so the grid's background doesn't show. */}
      {Array.from({ length: (4 - (counters.length % 4)) % 4 }, (_, i) => (
        <div key={`pad-${i}`} className="hidden bg-surface md:block" />
      ))}
    </div>
  );
}

function ClientCard({
  title,
  identity,
  c,
}: {
  title: string;
  identity: string;
  c: ClientState;
}) {
  return (
    <Card>
      <CardHeader
        title={title}
        description={
          <>
            Diameter identity <span className="mono">{identity}</span>: its
            connections to the charging peers, and what it counted since it
            started.
          </>
        }
      />
      {!c.available ? (
        <p className="px-4 py-3 text-[13px] text-warn">
          Can't be read{c.reason ? `: ${c.reason}` : "."}
        </p>
      ) : c.peers.length === 0 ? (
        <p className="px-4 py-3 text-[13px] text-fg-muted">
          No charging peers configured.
        </p>
      ) : (
        <Table>
          <thead>
            <tr>
              <Th>Peer</Th>
              <Th>Address</Th>
              <Th>State</Th>
              <Th>Applications</Th>
              <Th>Since</Th>
              <Th>Last error</Th>
            </tr>
          </thead>
          <tbody>
            {c.peers.map((p) => (
              <tr key={p.peer}>
                <Td className="mono text-[12.5px]">{p.peer}</Td>
                <Td className="mono text-[12px]">
                  {p.address}:{p.port}
                </Td>
                <Td>
                  <Badge tone={peerStateTone(p.up, p.state)}>
                    {p.up ? "up" : "down"} · {p.state}
                  </Badge>
                </Td>
                <Td className="text-[12px]">{p.apps.join(", ") || "—"}</Td>
                <Td className="text-[12px] text-fg-muted">
                  {p.since ? fmtTime(p.since) : "—"}
                </Td>
                <Td className="text-[12px] text-fg-muted">
                  {p.last_error ? (
                    <span title={fmtTime(p.last_error_at)}>
                      {p.last_error}
                    </span>
                  ) : (
                    "—"
                  )}
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      {c.available && <Counters counters={c.counters} />}
    </Card>
  );
}

function GatewayCard({ g, host }: { g: GatewayState; host: string }) {
  return (
    <Card>
      <CardHeader
        title="CHF gateway: easyims-chfgw"
        description={
          <>
            Diameter identity <span className="mono">{host}</span>: takes the
            S-CSCF's and the SMSC's Ro and sends Nchf_ConvergedCharging to the
            CHF.
          </>
        }
      />
      {!g.available ? (
        <p className="px-4 py-3 text-[13px] text-warn">
          Can't be read{g.reason ? `: ${g.reason}` : "."}
        </p>
      ) : (
        <>
          <dl className="grid grid-cols-2 gap-x-6 gap-y-2 px-4 py-3 text-[13px] md:grid-cols-4">
            <Fact label="Version" value={g.version || "—"} />
            <Fact
              label="Running since"
              value={g.started ? fmtTime(g.started) : "—"}
            />
            <Fact label="Listening on" value={<span className="mono">{g.listen}</span>} />
            <Fact label="Charging sessions" value={g.sessions.toLocaleString()} />
            <Fact
              label="Sessions across restarts"
              value={
                !g.sessions_saved ? (
                  <span className="text-warn">not saved</span>
                ) : g.save_error ? (
                  <span className="text-warn" title={g.save_error}>
                    saving failed: {g.save_error}
                  </span>
                ) : (
                  <span
                    title="Open sessions are saved to disk: after a restart the gateway carries them on (restored) and releases on the CHF those idle too long (released)."
                  >
                    saved; {g.sessions_restored.toLocaleString()} restored,{" "}
                    {g.sessions_released.toLocaleString()} released
                  </span>
                )
              }
            />
            {g.nrf_enabled && (
              <Fact
                label="NRF discovery"
                value={
                  g.nrf_error ? (
                    <span className="text-warn">{g.nrf_error}</span>
                  ) : (
                    `searched ${fmtRelative(g.nrf_last_search)}`
                  )
                }
              />
            )}
            {g.oauth2_enabled && (
              <Fact
                label="OAuth2 token"
                value={
                  g.oauth2_error ? (
                    <span className="text-warn">{g.oauth2_error}</span>
                  ) : g.token_valid_until ? (
                    `valid until ${fmtTime(g.token_valid_until)}`
                  ) : (
                    "none yet"
                  )
                }
              />
            )}
          </dl>
          <div className="border-t border-line">
            <p className="label-caps px-4 pt-3">CHFs</p>
            {g.chfs.length === 0 ? (
              <p className="px-4 py-3 text-[13px] text-fg-muted">
                No CHF known yet.
              </p>
            ) : (
              <Table>
                <thead>
                  <tr>
                    <Th>apiRoot</Th>
                    <Th>Source</Th>
                    <Th>State</Th>
                    <Th className="text-right">Latency</Th>
                    <Th>Last answer</Th>
                    <Th>Last error</Th>
                  </tr>
                </thead>
                <tbody>
                  {g.chfs.map((h) => (
                    <tr key={h.uri}>
                      <Td className="mono text-[12px]">{h.uri}</Td>
                      <Td className="text-[12px]">
                        {h.source === "nrf" ? "NRF" : "configured"}
                      </Td>
                      <Td>
                        <Badge tone={h.up ? "ok" : "err"}>
                          {h.up ? "answering" : "not answering"}
                        </Badge>
                      </Td>
                      <Td className="text-right text-[12px] tabular-nums">
                        {h.latency_ms ? `${Math.round(h.latency_ms)} ms` : "—"}
                      </Td>
                      <Td className="text-[12px] text-fg-muted">
                        {fmtRelative(h.last_ok)}
                      </Td>
                      <Td className="text-[12px] text-fg-muted">
                        {h.last_error ? (
                          <span title={fmtTime(h.last_error_at)}>
                            {h.last_error}
                          </span>
                        ) : (
                          "—"
                        )}
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
          </div>
          <div className="border-t border-line">
            <p className="label-caps px-4 pt-3">Diameter clients connected</p>
            {g.peers.length === 0 ? (
              <p className="px-4 py-3 text-[13px] text-warn">
                Neither the S-CSCF nor the SMSC is connected to the gateway.
              </p>
            ) : (
              <Table>
                <thead>
                  <tr>
                    <Th>Client</Th>
                    <Th>Address</Th>
                    <Th>Connected since</Th>
                    <Th>Last watchdog</Th>
                  </tr>
                </thead>
                <tbody>
                  {g.peers.map((p) => (
                    <tr key={`${p.origin_host}-${p.address}`}>
                      <Td className="mono text-[12.5px]">{p.origin_host}</Td>
                      <Td className="mono text-[12px]">{p.address}</Td>
                      <Td className="text-[12px] text-fg-muted">
                        {fmtTime(p.connected_since)}
                      </Td>
                      <Td className="text-[12px] text-fg-muted">
                        {fmtRelative(p.last_watchdog)}
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
          </div>
          <Counters counters={g.counters} />
        </>
      )}
    </Card>
  );
}

function Fact({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="truncate text-[11.5px] text-fg-muted">{label}</dt>
      <dd className="truncate">{value}</dd>
    </div>
  );
}

/* ---------- Requirements ---------- */

function RequirementsTab({
  dirty,
  goSettings,
}: {
  dirty: boolean;
  goSettings: () => void;
}) {
  const q = useQuery({
    queryKey: ["charging-checklist"],
    queryFn: () => unwrap(api.GET("/charging/checklist")),
    refetchOnMount: "always",
  });
  const d = q.data;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="What the charging system and the packet core need"
          description={
            d
              ? `For the saved settings; checked ${fmtRelative(d.checked_at)}.`
              : "For the saved settings."
          }
          actions={
            <Button
              size="sm"
              variant="ghost"
              onClick={() => void q.refetch()}
              loading={q.isFetching}
            >
              <RefreshCw className="size-3.5" /> Check again
            </Button>
          }
        />
        <div className="space-y-2 px-4 py-3 text-[13px]">
          {d?.sigscale ? (
            <p>
              <Badge tone="info">SigScale API</Badge>{" "}
              Checked with SigScale's API (read-only): the client entry, the
              subscribers by MSISDN and their credit.
            </p>
          ) : (
            <p className="text-fg-muted">
              EasyIMS can't see inside the charging system, so most items are
              to check by hand. With a SigScale OCS, set its API address in{" "}
              <button
                type="button"
                className="text-accent hover:underline"
                onClick={goSettings}
              >
                Settings
              </button>{" "}
              and the client entry, the subscribers and their credit are
              checked automatically.
            </p>
          )}
          {dirty && (
            <p className="text-warn">
              You have unsaved changes: the checklist follows the saved
              settings.
            </p>
          )}
        </div>
      </Card>
      <ErrorBox error={q.error} />
      {!d && !q.error && (
        <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
          <Spinner /> Checking…
        </Card>
      )}
      {d && d.items.length === 0 && (
        <Card>
          <Empty title="Nothing to check">
            The saved settings need nothing from the charging system.
          </Empty>
        </Card>
      )}
      {d &&
        d.items.map((it) => (
          <Card key={it.key}>
            <div className="flex items-start gap-3 px-4 py-3">
              <Badge tone={checkTone[it.state]} className="mt-0.5 shrink-0">
                {checkLabel[it.state]}
              </Badge>
              <div className="min-w-0 flex-1">
                <h3 className="text-sm font-semibold">{it.title}</h3>
                {it.detail && (
                  <p className="mt-0.5 text-[13px] text-fg-muted">
                    {it.detail}
                  </p>
                )}
                {it.steps.length > 0 && it.state !== "ok" && (
                  <ol className="mt-2 list-decimal space-y-1 pl-5 text-[13px]">
                    {it.steps.map((s, i) => (
                      <li key={i}>{s}</li>
                    ))}
                  </ol>
                )}
              </div>
            </div>
          </Card>
        ))}
      <p className="text-xs text-fg-subtle">
        See{" "}
        <Link
          to="/docs/$section/$slug"
          params={{ section: "ims", slug: "charging" }}
          className="text-accent hover:underline"
        >
          Charging (Ro)
        </Link>{" "}
        for what each item means.
      </p>
    </div>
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
        A charging change restarts the S-CSCF (and the SMSC when SMS is
        charged); calls in progress through the S-CSCF are dropped. The CHF
        gateway starts, restarts or stops with CHF mode. If other IMS settings
        in the saved draft changed too, their services restart as well.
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
        confirmTitle="Deploy the charging settings?"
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
    void qc.invalidateQueries({ queryKey: ["charging"] });
    void qc.invalidateQueries({ queryKey: ["charging-status"] });
    void qc.invalidateQueries({ queryKey: ["charging-checklist"] });
    void qc.invalidateQueries({ queryKey: ["ims-site"] });
    void qc.invalidateQueries({ queryKey: ["ims-overview"] });
  }, [done, qc]);
  return (
    <DeployStep
      jobId={jobId}
      onBack={onBack}
      successText="Deployed: the S-CSCF (and the SMSC and the CHF gateway, where they charge) run the new charging settings."
    />
  );
}
