import { Fragment, lazy, Suspense, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Link,
  useNavigate,
  useParams,
  useSearch,
} from "@tanstack/react-router";
import {
  ArrowLeft,
  Braces,
  CreditCard,
  KeyRound,
  LogOut,
  Network,
  Pencil,
  Phone,
  PhoneForwarded,
  Power,
  Trash2,
  UserRound,
  Voicemail,
} from "lucide-react";
import { api, ApiError, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import { AccessBadge } from "@/components/AccessBadge";
import { DeviceLabel } from "@/components/DeviceLabel";
import { SubscriberDIDs } from "@/components/pstn/dids";
import {
  RegistrationAccess,
  useUEAccess,
  WrongAPNPanel,
} from "@/components/wifi/access";
import { identityKeys } from "@/lib/wifi";
import { ServicesTab } from "@/components/mmtel/services";
import { VoicemailTab } from "@/components/mmtel/voicemail";
import {
  emptyKeys,
  KeyFields,
  keysBody,
  keysValid,
  SecretInput,
  type KeyForm,
} from "@/components/subscribers/keys";
import {
  DeregisterDialog,
  RegistrationCard,
  watchMs,
  type DeregisterResult,
} from "@/components/subscribers/deregister";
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
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
  Textarea,
} from "@/components/ui";

// Monaco is heavy; only the Advanced tab needs it.
const CodeEditor = lazy(() =>
  import("@/components/monaco/editors").then((m) => ({
    default: m.CodeEditor,
  })),
);

type Detail = Schemas["SubscriberDetail"];
type Options = Schemas["SubscriberOptions"];
type UpdateBody = Schemas["Update"];
type APN = Schemas["APNInfo"];
type Rule = Schemas["RoamingRuleInfo"];

const tabs = [
  { key: "overview", label: "Overview", icon: UserRound },
  { key: "sim", label: "SIM & authentication", icon: CreditCard },
  { key: "packet", label: "Packet core", icon: Network },
  { key: "ims", label: "IMS", icon: Phone },
  { key: "services", label: "Supplementary services", icon: PhoneForwarded },
  { key: "voicemail", label: "Voicemail", icon: Voicemail },
  { key: "advanced", label: "Advanced", icon: Braces },
] as const;
type Tab = (typeof tabs)[number]["key"];

const maxInt32 = 2147483647;
const maxSQN = 2 ** 48 - 1;

/* ---------- formatting ---------- */

function Val({ v, mono = true }: { v: unknown; mono?: boolean }) {
  if (v === null || v === undefined || v === "")
    return <span className="text-fg-subtle">—</span>;
  if (typeof v === "boolean") return <span>{v ? "yes" : "no"}</span>;
  return <span className={cn(mono && "mono")}>{String(v)}</span>;
}

function When({ ts }: { ts?: string | null }) {
  if (!ts) return <span className="text-fg-subtle">—</span>;
  return (
    <span>
      {fmtTime(ts)} <span className="text-fg-subtle">({fmtRelative(ts)})</span>
    </span>
  );
}

function fmtRate(n?: number | null) {
  if (n === null || n === undefined) return "—";
  const units: [number, string][] = [
    [1e9, "Gbit/s"],
    [1e6, "Mbit/s"],
    [1e3, "kbit/s"],
  ];
  for (const [f, u] of units) if (n >= f) return `${+(n / f).toFixed(2)} ${u}`;
  return `${n} bit/s`;
}

const ipVersions: Record<number, string> = {
  0: "IPv4",
  1: "IPv6",
  2: "IPv4v6",
  3: "IPv4 or IPv6",
};
const ipVersion = (v?: number | null) =>
  v === null || v === undefined ? "—" : (ipVersions[v] ?? String(v));

const namLabels: Record<number, string> = {
  0: "Packet and circuit",
  2: "Packet only",
};

const algoLabels: Record<string, string> = {
  "1": "COMP128v1",
  "2": "COMP128v2",
  "3": "COMP128v3",
  "4": "Milenage (2G values from the 3G keys)",
};
const algoLabel = (a?: string | null) =>
  !a
    ? "pyHSS default (COMP128v3)"
    : (algoLabels[a] ?? `${a} (Milenage, 2G values from the 3G keys)`);

/** KV is a read-only list of labelled values. */
function KV({ items }: { items: [string, ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[minmax(110px,max-content)_1fr] content-start gap-x-6 gap-y-2 p-4 text-[13px]">
      {items.map(([k, v]) => (
        <Fragment key={k}>
          <dt className="text-fg-muted">{k}</dt>
          <dd className="min-w-0 break-words">{v}</dd>
        </Fragment>
      ))}
    </dl>
  );
}

const digits = (v: string) => v.replace(/\D/g, "");

/* ---------- data ---------- */

function useUpdate(imsi: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: UpdateBody) =>
      unwrap(
        api.PATCH("/subscribers/{imsi}", { params: { path: { imsi } }, body }),
      ),
    onSuccess: (d) => {
      qc.setQueryData(["subscriber", imsi], d);
      void qc.invalidateQueries({ queryKey: ["subscribers"] });
    },
  });
}

/**
 * Section is a card with a read-only view and an edit form. Saving sends
 * only the fields that changed since editing started.
 */
function Section<F extends Record<string, unknown>>({
  imsi,
  title,
  description,
  writable,
  from,
  toBody,
  invalid,
  force = [],
  view,
  form,
}: {
  imsi: string;
  title: string;
  description?: ReactNode;
  writable: boolean;
  from: () => F;
  toBody: (changed: (keyof F)[], f: F) => UpdateBody;
  invalid?: (f: F) => string | undefined;
  /** Fields to send even if unchanged (to repair stored values). */
  force?: (keyof F)[];
  view: ReactNode;
  form: (f: F, set: (patch: Partial<F>) => void) => ReactNode;
}) {
  const [edit, setEdit] = useState<{ base: F; f: F }>();
  const update = useUpdate(imsi);
  const problem = edit && invalid?.(edit.f);
  const save = () => {
    if (!edit) return;
    const changed = (Object.keys(edit.f) as (keyof F)[]).filter(
      (k) =>
        force.includes(k) ||
        JSON.stringify(edit.f[k]) !== JSON.stringify(edit.base[k]),
    );
    if (!changed.length) {
      setEdit(undefined);
      return;
    }
    update.mutate(toBody(changed, edit.f), {
      onSuccess: () => setEdit(undefined),
    });
  };
  return (
    <Card>
      <CardHeader
        title={title}
        description={description}
        actions={
          writable &&
          (edit ? (
            <>
              <Button
                size="sm"
                variant="ghost"
                onClick={() => {
                  setEdit(undefined);
                  update.reset();
                }}
              >
                Cancel
              </Button>
              <Button
                size="sm"
                variant="primary"
                disabled={!!problem}
                loading={update.isPending}
                onClick={save}
              >
                Save
              </Button>
            </>
          ) : (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                const f = from();
                setEdit({ base: f, f: structuredClone(f) });
              }}
            >
              <Pencil className="size-3.5" /> Edit
            </Button>
          ))
        }
      />
      {edit ? (
        <div className="space-y-4 p-4">
          <ErrorBox error={update.error} />
          {problem && (
            <p className="text-xs text-err" role="alert">
              {problem}
            </p>
          )}
          {form(edit.f, (patch) =>
            setEdit((e) => e && { ...e, f: { ...e.f, ...patch } }),
          )}
        </div>
      ) : (
        view
      )}
    </Card>
  );
}

/** pick copies the changed fields of f into a request body. */
function pick<F extends Record<string, unknown>>(
  changed: (keyof F)[],
  f: F,
  map: Partial<Record<keyof F, (v: never) => unknown>> = {},
): UpdateBody {
  const body: Record<string, unknown> = {};
  for (const k of changed) {
    const fn = map[k] as ((v: unknown) => unknown) | undefined;
    body[k as string] = fn ? fn(f[k]) : f[k];
  }
  return body as UpdateBody;
}

/* ---------- page ---------- */

export function SubscriberDetailPage() {
  const { imsi } = useParams({ strict: false }) as { imsi: string };
  const search = useSearch({ strict: false }) as { tab?: string };
  const tab: Tab = tabs.some((t) => t.key === search.tab)
    ? (search.tab as Tab)
    : "overview";
  const navigate = useNavigate();
  const can = useCan();
  const writable = can("subscribers.write");
  const canDeregister = can("subscribers.deregister");
  const qc = useQueryClient();
  // After a de-registration the page watches closely for a while.
  const [watchUntil, setWatchUntil] = useState(0);
  const [lastDereg, setLastDereg] = useState<DeregisterResult>();
  const [deregistering, setDeregistering] = useState(false);
  const fast = Date.now() < watchUntil;
  const { data: s, error } = useQuery({
    queryKey: ["subscriber", imsi],
    queryFn: () =>
      unwrap(api.GET("/subscribers/{imsi}", { params: { path: { imsi } } })),
    refetchInterval: () => (Date.now() < watchUntil ? 2_000 : 10_000),
  });
  const { data: opts } = useQuery({
    queryKey: ["subscriber-options"],
    queryFn: () => unwrap(api.GET("/subscribers/options")),
    staleTime: 30_000,
  });
  const { data: site } = useQuery({
    queryKey: ["ims-site"],
    queryFn: () => unwrap(api.GET("/ims/site")),
    staleTime: 60_000,
  });
  const domain = site?.effective.domain;

  const toggle = useUpdate(imsi);
  const [disabling, setDisabling] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [keys, setKeys] = useState<KeyForm>();
  const del = useMutation({
    mutationFn: () =>
      unwrap(api.DELETE("/subscribers/{imsi}", { params: { path: { imsi } } })),
    onSuccess: () => {
      qc.removeQueries({ queryKey: ["subscriber", imsi] });
      void qc.invalidateQueries({ queryKey: ["subscribers"] });
      void navigate({ to: "/subscribers" });
    },
  });
  const setTab = (t: Tab) =>
    navigate({
      to: "/subscribers/$imsi",
      params: { imsi },
      search: t === "overview" ? {} : { tab: t },
      replace: true,
    });

  const back = (
    <Link
      to="/subscribers"
      className="mb-3 inline-flex items-center gap-1.5 text-[12.5px] text-fg-muted hover:text-fg"
    >
      <ArrowLeft className="size-3.5" /> Subscribers
    </Link>
  );

  if (!s) {
    const notFound = error instanceof ApiError && error.status === 404;
    return (
      <Page>
        {back}
        {notFound ? (
          <Card>
            <Empty
              icon={<UserRound className="size-5" />}
              title={`No subscriber with IMSI ${imsi}`}
            >
              It may have been deleted.
            </Empty>
          </Card>
        ) : error ? (
          <ErrorBox error={error} />
        ) : (
          <Spinner />
        )}
      </Page>
    );
  }

  return (
    <Page>
      {back}
      <PageHeader
        icon={<UserRound className="size-4.5" />}
        title={s.imsi}
        description={
          <span className="flex flex-wrap items-center gap-2">
            <span className="mono">
              {s.msisdn}
              {s.extra_msisdns.length > 0 && ` +${s.extra_msisdns.length} more`}
            </span>
            {s.enabled ? (
              <Badge tone="ok">enabled</Badge>
            ) : (
              <Badge tone="warn">disabled</Badge>
            )}
            {s.registered ? (
              <Badge tone="ok">
                <Dot tone="ok" /> IMS-registered
              </Badge>
            ) : (
              <Badge>not registered</Badge>
            )}
            <HeaderAccess s={s} />
            <DeviceLabel ids={[s.imsi, s.msisdn, ...s.extra_msisdns]} />
          </span>
        }
        actions={
          (writable || canDeregister) && (
            <>
              {canDeregister && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => setDeregistering(true)}
                  title="End the phone's IMS registration from the network side"
                >
                  <LogOut className="size-3.5" /> De-register
                </Button>
              )}
              {writable && (
                <>
                  <Button
                    variant="outline"
                    size="sm"
                    loading={toggle.isPending}
                    onClick={() =>
                      s.enabled
                        ? setDisabling(true)
                        : toggle.mutate({ enabled: true })
                    }
                  >
                    <Power className="size-3.5" />
                    {s.enabled ? "Disable" : "Enable"}
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => setKeys(emptyKeys)}
                  >
                    <KeyRound className="size-3.5" /> Replace SIM keys
                  </Button>
                  <Button
                    variant="danger"
                    size="sm"
                    onClick={() => setDeleting(true)}
                  >
                    <Trash2 className="size-3.5" /> Delete
                  </Button>
                </>
              )}
            </>
          )
        }
      />
      <ErrorBox error={error ?? toggle.error} className="mb-4" />

      <div
        role="tablist"
        className="mb-4 flex gap-1 overflow-x-auto border-b border-line"
      >
        {tabs.map((t) => {
          const Icon = t.icon;
          return (
            <button
              key={t.key}
              role="tab"
              aria-selected={tab === t.key}
              onClick={() => setTab(t.key)}
              className={cn(
                "-mb-px inline-flex items-center gap-1.5 border-b-2 px-3 py-2 text-[13px] whitespace-nowrap transition-colors",
                tab === t.key
                  ? "border-accent font-medium text-fg"
                  : "border-transparent text-fg-muted hover:text-fg",
              )}
            >
              <Icon className="size-3.5" />
              {t.label}
            </button>
          );
        })}
      </div>

      {tab === "overview" && (
        <OverviewTab s={s} domain={domain} fast={fast} lastDereg={lastDereg} />
      )}
      {tab === "sim" && (
        <SIMTab
          s={s}
          writable={writable}
          onReplaceKeys={() => setKeys(emptyKeys)}
        />
      )}
      {tab === "packet" && <PacketTab s={s} opts={opts} writable={writable} />}
      {tab === "ims" && (
        <IMSTab s={s} opts={opts} writable={writable} domain={domain} />
      )}
      {tab === "services" && <ServicesTab imsi={s.imsi} writable={writable} />}
      {tab === "voicemail" && (
        <VoicemailTab imsi={s.imsi} writable={writable} />
      )}
      {tab === "advanced" && <AdvancedTab s={s} />}

      {keys && (
        <ReplaceKeysDialog
          imsi={imsi}
          k={keys}
          setK={setKeys}
          onClose={() => setKeys(undefined)}
        />
      )}
      <Confirm
        open={disabling}
        onOpenChange={setDisabling}
        title={`Disable ${imsi}?`}
        danger
        confirmLabel="Disable"
        loading={toggle.isPending}
        onConfirm={() =>
          toggle.mutate(
            { enabled: false },
            { onSettled: () => setDisabling(false) },
          )
        }
      >
        The HSS refuses its registrations and authentications. A phone that is
        registered now stays registered until it registers again: use{" "}
        <b>De-register</b> and <b>block</b> to end that registration too. If a
        serving MME is recorded, pyHSS also sends it a Cancel-Location.
      </Confirm>
      <DeregisterDialog
        imsi={imsi}
        open={deregistering}
        onOpenChange={setDeregistering}
        canBlock={writable}
        onDone={(r) => {
          setLastDereg(r);
          setWatchUntil(Date.now() + watchMs);
          if (tab !== "overview") setTab("overview");
        }}
      />
      <Confirm
        open={deleting}
        onOpenChange={setDeleting}
        title={`Delete ${imsi}?`}
        danger
        confirmLabel="Delete"
        loading={del.isPending}
        onConfirm={() => del.mutate()}
      >
        <ErrorBox error={del.error} className="mb-3" />
        The subscriber is removed from the HSS and can no longer register.
        Nothing changes in the packet core.
      </Confirm>
    </Page>
  );
}

/* ---------- overview ---------- */

function OverviewTab({
  s,
  domain,
  fast,
  lastDereg,
}: {
  s: Detail;
  domain?: string;
  fast: boolean;
  lastDereg?: DeregisterResult;
}) {
  const sub = s.subscriber;
  const ims = s.ims;
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader title="Identity" />
        <KV
          items={[
            ["IMSI", <Val key="i" v={s.imsi} />],
            ["MSISDN", <Val key="m" v={s.msisdn} />],
            [
              "Device",
              <DeviceLabel
                key="dev"
                ids={[s.imsi, s.msisdn, ...s.extra_msisdns]}
                empty="never seen registering"
              />,
            ],
            [
              "Additional MSISDNs",
              s.extra_msisdns.length ? (
                <span className="mono">{s.extra_msisdns.join(", ")}</span>
              ) : (
                <Val v="" />
              ),
            ],
            ["ICCID", <Val key="c" v={s.auc.iccid} />],
            [
              "SIM",
              <span key="k">
                {[
                  s.auc.esim ? "eSIM" : null,
                  s.auc.sim_vendor,
                  s.auc.batch_name && `batch ${s.auc.batch_name}`,
                ]
                  .filter(Boolean)
                  .join(" · ") || "—"}
              </span>,
            ],
            [
              "Keys",
              <span key="keys">
                K {s.secrets.ki ? "set" : "missing"} · OPc{" "}
                {s.secrets.opc ? "set" : "missing"} · AMF{" "}
                <span className="mono">{s.auc.amf}</span>
              </span>,
            ],
            [
              "IMPI",
              domain ? <Val key="impi" v={`${s.imsi}@${domain}`} /> : "—",
            ],
          ]}
        />
      </Card>
      <Card>
        <CardHeader title="Status" />
        <KV
          items={[
            [
              "HSS access",
              s.enabled ? (
                <span className="inline-flex items-center gap-1.5">
                  <Dot tone="ok" /> enabled
                </span>
              ) : (
                <span className="inline-flex items-center gap-1.5">
                  <Dot tone="warn" /> disabled: registration is refused
                </span>
              ),
            ],
            [
              "IMS registration",
              s.registered ? (
                <span className="inline-flex items-center gap-1.5">
                  <Dot tone="ok" /> registered
                </span>
              ) : (
                <span className="inline-flex items-center gap-1.5 text-fg-muted">
                  <Dot /> not registered
                </span>
              ),
            ],
            ["S-CSCF", <Val key="s" v={ims?.scscf} />],
            ["Since", <When key="st" ts={ims?.scscf_timestamp} />],
            ["P-CSCF", <Val key="p" v={ims?.pcscf} />],
            ["Serving MME", <Val key="mme" v={sub.serving_mme} />],
            ["Attached", <When key="mt" ts={sub.serving_mme_timestamp} />],
            [
              "PDN sessions",
              s.serving_apns.length ? (
                <span>
                  {s.serving_apns
                    .map((a) => a.apn ?? `APN ${a.apn_id}`)
                    .join(", ")}
                </span>
              ) : (
                <span className="text-fg-subtle">none reported</span>
              ),
            ],
          ]}
        />
        <div className="flex gap-2 border-t border-line px-4 py-2.5">
          <Link to="/logs" search={{ unit: "kamailio-scscf.service" }}>
            <Button variant="ghost" size="sm">
              S-CSCF log
            </Button>
          </Link>
          <Link to="/logs" search={{ unit: "pyhss-diameter.service" }}>
            <Button variant="ghost" size="sm">
              HSS Diameter log
            </Button>
          </Link>
        </div>
      </Card>
      <RegistrationCard s={s} fast={fast} last={lastDereg} />
      <AccessCard s={s} />
      <SubscriberDIDs
        msisdns={[s.msisdn, ...s.extra_msisdns].filter(Boolean)}
      />
      {!ims && (
        <Callout tone="warn">
          pyHSS has no IMS subscriber record for this IMSI, so it can't register
          to the IMS. Delete and re-add the subscriber to create one.
        </Callout>
      )}
    </div>
  );
}

/* ---------- access (LTE, 5G NR, Wi-Fi) ---------- */

/** useSubscriberAccess asks the P-CSCF about the subscriber's phones, by
 * IMSI and every MSISDN: the user parts of its IMPI and IMPUs. */
function useSubscriberAccess(s: Detail) {
  const can = useCan();
  const allowed = can("services.read");
  const ids = identityKeys([s.imsi, s.msisdn, ...s.extra_msisdns]);
  return { allowed, q: useUEAccess(ids, allowed) };
}

/** HeaderAccess puts one badge per access in use beside the title. */
function HeaderAccess({ s }: { s: Detail }) {
  const { allowed, q } = useSubscriberAccess(s);
  if (!allowed || !q.data?.available) return null;
  const seen = [...new Set(q.data.ues.map((u) => u.access))];
  return (
    <>
      {seen.map((a) => (
        <AccessBadge key={a} access={a} linked />
      ))}
    </>
  );
}

/**
 * AccessCard shows each of the subscriber's registrations with its access,
 * and the Wi-Fi registrations the P-CSCF refused for this subscriber.
 */
function AccessCard({ s }: { s: Detail }) {
  const { allowed, q } = useSubscriberAccess(s);
  if (!allowed) return null;
  const st = q.data;
  return (
    <Card>
      <CardHeader
        title="Access"
        description="How each registration reached the IMS: LTE, 5G NR (New Radio) or Wi-Fi calling. Read from the P-CSCF, the IMS entry point the phone talks to, as it saw the phone's last registration."
      />
      {q.error ? (
        <ErrorBox error={q.error} className="m-4" />
      ) : !st ? (
        <div className="px-4 py-3">
          <Spinner />
        </div>
      ) : !st.available ? (
        <p className="px-4 py-3 text-[12.5px] text-fg-muted">
          Not known right now{st.reason ? `: ${st.reason}` : ""}.
        </p>
      ) : st.ues.length === 0 ? (
        <p className="px-4 py-3 text-[12.5px] text-fg-muted">
          No phone of this subscriber is registered at the P-CSCF.
        </p>
      ) : (
        <RegistrationAccess ues={st.ues} />
      )}
      {st && st.wrong_apn.length > 0 && (
        <div className="border-t border-line p-4">
          <WrongAPNPanel entries={st.wrong_apn} help={st.wrong_apn_help} />
        </div>
      )}
    </Card>
  );
}

/* ---------- SIM ---------- */

type SIMForm = {
  iccid: string;
  batch_name: string;
  sim_vendor: string;
  esim: boolean;
  lpa: string;
  misc1: string;
  misc2: string;
  misc3: string;
  misc4: string;
};

type AuthForm = { amf: string; sqn: string; algo: string };

const simSecrets = [
  {
    key: "pin1",
    label: "PIN1",
    hint: "4–8 digits",
    re: /^\d{4,8}$/,
    digits: true,
    max: 8,
  },
  {
    key: "pin2",
    label: "PIN2",
    hint: "4–8 digits",
    re: /^\d{4,8}$/,
    digits: true,
    max: 8,
  },
  {
    key: "puk1",
    label: "PUK1",
    hint: "8 digits",
    re: /^\d{8}$/,
    digits: true,
    max: 8,
  },
  {
    key: "puk2",
    label: "PUK2",
    hint: "8 digits",
    re: /^\d{8}$/,
    digits: true,
    max: 8,
  },
  {
    key: "adm1",
    label: "ADM1",
    hint: "8–20 hexadecimal digits",
    re: /^[0-9a-f]{8,20}$/i,
    digits: false,
    max: 20,
  },
  {
    key: "kid",
    label: "KID",
    hint: "OTA key, up to 20 hexadecimal digits",
    re: /^[0-9a-f]{1,20}$/i,
    digits: false,
    max: 20,
  },
  {
    key: "psk",
    label: "PSK",
    hint: "OTA key, up to 128 hexadecimal digits",
    re: /^[0-9a-f]{1,128}$/i,
    digits: false,
    max: 128,
  },
  {
    key: "des",
    label: "DES",
    hint: "OTA key, up to 128 hexadecimal digits",
    re: /^[0-9a-f]{1,128}$/i,
    digits: false,
    max: 128,
  },
] as const;
type SIMSecret = (typeof simSecrets)[number];

function SIMTab({
  s,
  writable,
  onReplaceKeys,
}: {
  s: Detail;
  writable: boolean;
  onReplaceKeys: () => void;
}) {
  const a = s.auc;
  const [secret, setSecret] = useState<SIMSecret>();
  const [clearing, setClearing] = useState<SIMSecret>();
  const qc = useQueryClient();
  const putSecrets = useMutation({
    mutationFn: (body: Schemas["SIMSecrets"]) =>
      unwrap(
        api.PUT("/subscribers/{imsi}/sim-secrets", {
          params: { path: { imsi: s.imsi } },
          body,
        }),
      ),
    onSuccess: () => {
      setClearing(undefined);
      void qc.invalidateQueries({ queryKey: ["subscriber", s.imsi] });
    },
  });
  const algoOptions = ["", "1", "2", "3", "4"];

  return (
    <div className="space-y-4">
      <Section<SIMForm>
        imsi={s.imsi}
        title="SIM card"
        description="Card identity and inventory data. Text fields left empty are cleared."
        writable={writable}
        from={() => ({
          iccid: a.iccid ?? "",
          batch_name: a.batch_name ?? "",
          sim_vendor: a.sim_vendor ?? "",
          esim: !!a.esim,
          lpa: a.lpa ?? "",
          misc1: a.misc1 ?? "",
          misc2: a.misc2 ?? "",
          misc3: a.misc3 ?? "",
          misc4: a.misc4 ?? "",
        })}
        toBody={(changed, f) => pick(changed, f)}
        invalid={(f) =>
          f.iccid && !/^\d{18,20}F?$/i.test(f.iccid)
            ? "ICCID must be 18–20 digits"
            : undefined
        }
        view={
          <KV
            items={[
              ["ICCID", <Val key="1" v={a.iccid} />],
              ["eSIM", <Val key="2" v={!!a.esim} />],
              ["LPA", <Val key="3" v={a.lpa} />],
              ["SIM vendor", <Val key="4" v={a.sim_vendor} mono={false} />],
              ["Batch", <Val key="5" v={a.batch_name} mono={false} />],
              ["Misc 1", <Val key="6" v={a.misc1} mono={false} />],
              ["Misc 2", <Val key="7" v={a.misc2} mono={false} />],
              ["Misc 3", <Val key="8" v={a.misc3} mono={false} />],
              ["Misc 4", <Val key="9" v={a.misc4} mono={false} />],
            ]}
          />
        }
        form={(f, set) => (
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="ICCID" hint="18–20 digits, printed on the SIM">
              <Input
                className="mono"
                maxLength={20}
                value={f.iccid}
                onChange={(e) =>
                  set({ iccid: e.target.value.replace(/[^\dFf]/g, "") })
                }
              />
            </Field>
            <Field label="SIM vendor">
              <Input
                maxLength={20}
                value={f.sim_vendor}
                onChange={(e) => set({ sim_vendor: e.target.value })}
              />
            </Field>
            <Field label="Batch name">
              <Input
                maxLength={20}
                value={f.batch_name}
                onChange={(e) => set({ batch_name: e.target.value })}
              />
            </Field>
            <div className="flex items-center gap-2.5 pt-5">
              <Switch
                checked={f.esim}
                onCheckedChange={(esim) => set({ esim })}
                label="eSIM"
              />
              <span className="text-sm">eSIM</span>
            </div>
            <div className="sm:col-span-2">
              <Field
                label="LPA activation code"
                hint="For an eSIM, e.g. LPA:1$smdp.example.com$MATCHING-ID"
              >
                <Input
                  className="mono"
                  maxLength={128}
                  value={f.lpa}
                  onChange={(e) => set({ lpa: e.target.value })}
                />
              </Field>
            </div>
            {(["misc1", "misc2", "misc3", "misc4"] as const).map((k, i) => (
              <Field key={k} label={`Misc ${i + 1}`}>
                <Input
                  maxLength={128}
                  value={f[k]}
                  onChange={(e) => set({ [k]: e.target.value })}
                />
              </Field>
            ))}
          </div>
        )}
      />

      <div className="space-y-4">
        <Section<AuthForm>
          imsi={s.imsi}
          title="Authentication"
          description="Milenage parameters the HSS uses with K and OPc."
          writable={writable}
          from={() => ({
            amf: a.amf,
            sqn: a.sqn === null || a.sqn === undefined ? "" : String(a.sqn),
            algo: a.algo ?? "",
          })}
          toBody={(changed, f) => pick(changed, f, { sqn: Number })}
          invalid={(f) =>
            !/^[0-9a-f]{4}$/i.test(f.amf)
              ? "AMF must be 4 hexadecimal digits"
              : !/^\d{1,15}$/.test(f.sqn) || Number(f.sqn) > maxSQN
                ? `SQN must be a number from 0 to ${maxSQN}`
                : undefined
          }
          view={
            <KV
              items={[
                ["AMF", <Val key="1" v={a.amf} />],
                ["SQN", <Val key="2" v={a.sqn} />],
                ["2G algorithm", <span key="3">{algoLabel(a.algo)}</span>],
                ["Last changed", <Val key="4" v={a.last_modified} />],
              ]}
            />
          }
          form={(f, set) => (
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="AMF" hint="4 hex digits; 8000 for most SIMs">
                <Input
                  className="mono uppercase"
                  maxLength={4}
                  value={f.amf}
                  onChange={(e) =>
                    set({ amf: e.target.value.replace(/[^0-9a-fA-F]/g, "") })
                  }
                />
              </Field>
              <Field label="SQN" hint="0 to 2^48−1">
                <Input
                  className="mono"
                  inputMode="numeric"
                  maxLength={15}
                  value={f.sqn}
                  onChange={(e) => set({ sqn: digits(e.target.value) })}
                />
              </Field>
              <div className="sm:col-span-2">
                <Field label="2G algorithm" hint="Used only for 2G/GSM access">
                  <Select
                    className="w-full"
                    value={f.algo}
                    onChange={(e) => set({ algo: e.target.value })}
                  >
                    {[
                      ...algoOptions,
                      ...(algoOptions.includes(f.algo) ? [] : [f.algo]),
                    ].map((o) => (
                      <option key={o} value={o}>
                        {o ? `${o}: ${algoLabel(o)}` : algoLabel(o)}
                      </option>
                    ))}
                  </Select>
                </Field>
              </div>
              <Callout tone="info" className="sm:col-span-2">
                pyHSS advances the SQN by 100 for each batch of vectors and
                resynchronises it when a SIM reports a sync failure. Set it by
                hand only to recover a SIM that keeps failing, or after moving a
                SIM from another HSS: use a value above the SIM's.
              </Callout>
            </div>
          )}
        />

        <Card>
          <CardHeader
            title="Keys and SIM secrets"
            description="Write-only: EasyIMS sends them to the HSS and never shows, stores or logs them. The HSS only reports whether each one is set."
          />
          <ErrorBox error={putSecrets.error} className="m-4 mb-0" />
          <Table>
            <tbody>
              <tr>
                <Td className="w-28 font-medium">K, OPc</Td>
                <Td>
                  <SetBadge set={s.secrets.ki && s.secrets.opc} />
                </Td>
                <Td className="text-right">
                  {writable && (
                    <Button size="sm" variant="ghost" onClick={onReplaceKeys}>
                      Replace
                    </Button>
                  )}
                </Td>
              </tr>
              {simSecrets.map((x) => (
                <tr key={x.key}>
                  <Td className="font-medium">{x.label}</Td>
                  <Td>
                    <SetBadge set={s.secrets[x.key]} />
                  </Td>
                  <Td className="text-right whitespace-nowrap">
                    {writable && (
                      <>
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => setSecret(x)}
                        >
                          {s.secrets[x.key] ? "Replace" : "Set"}
                        </Button>
                        {s.secrets[x.key] && (
                          <Button
                            size="sm"
                            variant="ghost"
                            className="text-err"
                            onClick={() => setClearing(x)}
                          >
                            Clear
                          </Button>
                        )}
                      </>
                    )}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        </Card>
      </div>

      {secret && (
        <SecretDialog
          imsi={s.imsi}
          x={secret}
          onClose={() => setSecret(undefined)}
        />
      )}
      <Confirm
        open={!!clearing}
        onOpenChange={(v) => !v && setClearing(undefined)}
        title={`Clear ${clearing?.label}?`}
        danger
        confirmLabel="Clear"
        loading={putSecrets.isPending}
        onConfirm={() => clearing && putSecrets.mutate({ [clearing.key]: "" })}
      >
        The value is removed from the HSS. Nothing changes on the SIM.
      </Confirm>
    </div>
  );
}

function SetBadge({ set }: { set: boolean }) {
  return set ? <Badge tone="ok">set</Badge> : <Badge>not set</Badge>;
}

function SecretDialog({
  imsi,
  x,
  onClose,
}: {
  imsi: string;
  x: SIMSecret;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [v, setV] = useState("");
  const put = useMutation({
    mutationFn: () =>
      unwrap(
        api.PUT("/subscribers/{imsi}/sim-secrets", {
          params: { path: { imsi } },
          body: { [x.key]: v },
        }),
      ),
    onSuccess: () => {
      setV("");
      void qc.invalidateQueries({ queryKey: ["subscriber", imsi] });
      onClose();
    },
  });
  const ok = x.re.test(v);
  return (
    <Dialog
      open
      onOpenChange={(o) => !o && onClose()}
      title={`Set ${x.label}`}
      description="Written to the HSS only; it can't be shown again."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={!ok}
            loading={put.isPending}
            onClick={() => put.mutate()}
          >
            Save
          </Button>
        </>
      }
    >
      <ErrorBox error={put.error} className="mb-3" />
      <Field
        label={x.label}
        hint={x.hint}
        error={v && !ok ? x.hint : undefined}
      >
        <SecretInput
          value={v}
          onChange={setV}
          autoFocus
          maxLength={x.max}
          placeholder={x.hint}
          allowed={x.digits ? /\D/g : /[^0-9a-fA-F]/g}
          upper={!x.digits}
        />
      </Field>
    </Dialog>
  );
}

function ReplaceKeysDialog({
  imsi,
  k,
  setK,
  onClose,
}: {
  imsi: string;
  k: KeyForm;
  setK: (k: KeyForm) => void;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const put = useMutation({
    mutationFn: () =>
      unwrap(
        api.PUT("/subscribers/{imsi}/keys", {
          params: { path: { imsi } },
          body: keysBody(k),
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["subscriber", imsi] });
      onClose();
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(o) => !o && onClose()}
      title="Replace SIM keys"
      description="For a SIM swap. Change them in the packet core too."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={!keysValid(k)}
            loading={put.isPending}
            onClick={() => put.mutate()}
          >
            Replace keys
          </Button>
        </>
      }
    >
      <ErrorBox error={put.error} className="mb-3" />
      <KeyFields k={k} set={setK} />
    </Dialog>
  );
}

/* ---------- packet core ---------- */

type SubForm = {
  default_apn: number;
  apn_list: number[];
  ue_ambr_dl: string;
  ue_ambr_ul: string;
  nam: number;
  subscribed_rau_tau_timer: string;
};

type RoamingForm = { roaming_enabled: boolean; roaming_rule_list: number[] };

const numOrEmpty = (n?: number | null) =>
  n === null || n === undefined ? "" : String(n);

function apnQoS(a: APN) {
  return (
    <>
      QCI <Val v={a.qci} /> · ARP <Val v={a.arp_priority} />
      {a.arp_preemption_capability ? " (may pre-empt)" : ""}
    </>
  );
}

function PacketTab({
  s,
  opts,
  writable,
}: {
  s: Detail;
  opts?: Options;
  writable: boolean;
}) {
  const sub = s.subscriber;
  const allAPNs = opts?.apns ?? s.apns;
  const allRules = opts?.roaming_rules ?? s.roaming_rules;
  const defaultAPN = s.apns.find((a) => a.apn_id === sub.default_apn);

  return (
    <div className="space-y-4">
      <Callout tone="info">
        Open5GS keeps its own subscriber data, and EasyIMS never changes it.
        These are the values this HSS answers with over S6a/S6d and Gx when a
        packet core asks it.
      </Callout>
      {s.missing_apns.length > 0 && (
        <Callout tone="warn">
          The APN list refers to APN ids that don't exist:{" "}
          {s.missing_apns.join(", ")}. Edit and save the subscription to drop
          them.
        </Callout>
      )}
      <Section<SubForm>
        imsi={s.imsi}
        title="Subscription"
        description="APNs, aggregate bit rates and timers."
        writable={writable}
        force={s.missing_apns.length ? ["apn_list"] : []}
        from={() => ({
          default_apn: sub.default_apn,
          apn_list: s.apns.map((a) => a.apn_id),
          ue_ambr_dl: numOrEmpty(sub.ue_ambr_dl),
          ue_ambr_ul: numOrEmpty(sub.ue_ambr_ul),
          nam: sub.nam ?? 0,
          subscribed_rau_tau_timer: numOrEmpty(sub.subscribed_rau_tau_timer),
        })}
        toBody={(changed, f) =>
          pick(changed, f, {
            ue_ambr_dl: Number,
            ue_ambr_ul: Number,
            subscribed_rau_tau_timer: Number,
          })
        }
        invalid={(f) => {
          if (!f.apn_list.length) return "Choose at least one APN";
          if (!f.apn_list.includes(f.default_apn))
            return "Choose the default APN";
          for (const [k, label] of [
            ["ue_ambr_dl", "UE-AMBR downlink"],
            ["ue_ambr_ul", "UE-AMBR uplink"],
            ["subscribed_rau_tau_timer", "The RAU/TAU timer"],
          ] as const) {
            if (!/^\d{1,10}$/.test(f[k]) || Number(f[k]) > maxInt32)
              return `${label} must be a number from 0 to ${maxInt32}`;
          }
          return undefined;
        }}
        view={
          <>
            <KV
              items={[
                [
                  "Default APN",
                  <span key="1" className="mono">
                    {defaultAPN?.apn ?? `APN ${sub.default_apn}`}
                  </span>,
                ],
                [
                  "UE-AMBR",
                  <span key="2">
                    ↓ {fmtRate(sub.ue_ambr_dl)} · ↑ {fmtRate(sub.ue_ambr_ul)}
                  </span>,
                ],
                [
                  "Network access mode",
                  <span key="3">
                    {sub.nam === null || sub.nam === undefined
                      ? "—"
                      : (namLabels[sub.nam] ?? sub.nam)}
                  </span>,
                ],
                [
                  "Periodic RAU/TAU timer",
                  <span key="4">
                    {sub.subscribed_rau_tau_timer === null ||
                    sub.subscribed_rau_tau_timer === undefined
                      ? "—"
                      : `${sub.subscribed_rau_tau_timer} s`}
                  </span>,
                ],
              ]}
            />
            <APNTable apns={s.apns} defaultID={sub.default_apn} />
          </>
        }
        form={(f, set) => (
          <div className="space-y-4">
            <div className="overflow-hidden rounded-md border border-line">
              <Table>
                <thead>
                  <tr>
                    <Th className="w-20">Allowed</Th>
                    <Th className="w-20">Default</Th>
                    <Th>APN</Th>
                    <Th>QoS</Th>
                    <Th>APN-AMBR</Th>
                    <Th>IP</Th>
                  </tr>
                </thead>
                <tbody>
                  {allAPNs.map((a) => {
                    const on = f.apn_list.includes(a.apn_id);
                    const isDefault = f.default_apn === a.apn_id;
                    return (
                      <tr key={a.apn_id}>
                        <Td>
                          <input
                            type="checkbox"
                            aria-label={`Allow ${a.apn}`}
                            checked={on}
                            disabled={isDefault}
                            onChange={() =>
                              set({
                                apn_list: on
                                  ? f.apn_list.filter((x) => x !== a.apn_id)
                                  : [...f.apn_list, a.apn_id],
                              })
                            }
                          />
                        </Td>
                        <Td>
                          <input
                            type="radio"
                            name="default-apn"
                            aria-label={`Default APN ${a.apn}`}
                            checked={isDefault}
                            onChange={() =>
                              set({
                                default_apn: a.apn_id,
                                apn_list: on
                                  ? f.apn_list
                                  : [...f.apn_list, a.apn_id],
                              })
                            }
                          />
                        </Td>
                        <Td className="mono">{a.apn}</Td>
                        <Td className="text-[12.5px]">{apnQoS(a)}</Td>
                        <Td className="text-[12.5px]">
                          ↓ {fmtRate(a.apn_ambr_dl)} · ↑{" "}
                          {fmtRate(a.apn_ambr_ul)}
                        </Td>
                        <Td className="text-[12.5px]">
                          {ipVersion(a.ip_version)}
                        </Td>
                      </tr>
                    );
                  })}
                </tbody>
              </Table>
            </div>
            <p className="text-xs text-fg-subtle">
              APNs are defined in the HSS; their QoS is read-only here.
            </p>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field
                label="UE-AMBR downlink (bit/s)"
                hint={fmtRate(Number(f.ue_ambr_dl || 0))}
              >
                <Input
                  className="mono"
                  inputMode="numeric"
                  value={f.ue_ambr_dl}
                  onChange={(e) => set({ ue_ambr_dl: digits(e.target.value) })}
                />
              </Field>
              <Field
                label="UE-AMBR uplink (bit/s)"
                hint={fmtRate(Number(f.ue_ambr_ul || 0))}
              >
                <Input
                  className="mono"
                  inputMode="numeric"
                  value={f.ue_ambr_ul}
                  onChange={(e) => set({ ue_ambr_ul: digits(e.target.value) })}
                />
              </Field>
              <Field label="Network access mode">
                <Select
                  className="w-full"
                  value={String(f.nam)}
                  onChange={(e) => set({ nam: Number(e.target.value) })}
                >
                  <option value="0">Packet and circuit (0)</option>
                  <option value="2">Packet only (2)</option>
                </Select>
              </Field>
              <Field
                label="Periodic RAU/TAU timer (s)"
                hint="Subscribed value sent to the MME/SGSN"
              >
                <Input
                  className="mono"
                  inputMode="numeric"
                  value={f.subscribed_rau_tau_timer}
                  onChange={(e) =>
                    set({ subscribed_rau_tau_timer: digits(e.target.value) })
                  }
                />
              </Field>
            </div>
          </div>
        )}
      />

      <Section<RoamingForm>
        imsi={s.imsi}
        title="Roaming"
        description="Outbound roaming rules this HSS applies to the subscriber."
        writable={writable}
        from={() => ({
          roaming_enabled: sub.roaming_enabled ?? true,
          roaming_rule_list: s.roaming_rules.map((r) => r.roaming_rule_id),
        })}
        toBody={(changed, f) => pick(changed, f)}
        view={
          <>
            <KV
              items={[
                [
                  "Roaming",
                  <span key="1">
                    {(sub.roaming_enabled ?? true) ? "allowed" : "not allowed"}
                  </span>,
                ],
              ]}
            />
            {s.roaming_rules.length > 0 && (
              <RuleTable rules={s.roaming_rules} />
            )}
          </>
        }
        form={(f, set) => (
          <div className="space-y-4">
            <div className="flex items-center gap-2.5">
              <Switch
                checked={f.roaming_enabled}
                onCheckedChange={(roaming_enabled) => set({ roaming_enabled })}
                label="Roaming allowed"
              />
              <span className="text-sm">Roaming allowed</span>
            </div>
            {allRules.length ? (
              <RuleTable
                rules={allRules}
                picked={f.roaming_rule_list}
                onToggle={(id) =>
                  set({
                    roaming_rule_list: f.roaming_rule_list.includes(id)
                      ? f.roaming_rule_list.filter((x) => x !== id)
                      : [...f.roaming_rule_list, id],
                  })
                }
              />
            ) : (
              <p className="text-sm text-fg-muted">
                No roaming rules are defined in the HSS. Without rules, the
                HSS's site-wide default for unknown networks applies.
              </p>
            )}
          </div>
        )}
      />

      <div className="space-y-4">
        <Card>
          <CardHeader
            title="Serving network"
            description="As last reported to the HSS."
          />
          <KV
            items={[
              ["MME", <Val key="1" v={sub.serving_mme} />],
              ["MME realm", <Val key="2" v={sub.serving_mme_realm} />],
              ["MME peer", <Val key="3" v={sub.serving_mme_peer} />],
              ["Attached", <When key="4" ts={sub.serving_mme_timestamp} />],
              ["SGSN", <Val key="5" v={sub.serving_sgsn} />],
              ["SGSN since", <When key="6" ts={sub.serving_sgsn_timestamp} />],
              ["MSC", <Val key="7" v={sub.serving_msc} />],
              ["MSC since", <When key="8" ts={sub.serving_msc_timestamp} />],
              ["VLR", <Val key="9" v={sub.serving_vlr} />],
              ["VLR since", <When key="10" ts={sub.serving_vlr_timestamp} />],
            ]}
          />
        </Card>
        <Card>
          <CardHeader title="Last location" />
          <KV
            items={[
              [
                "PLMN",
                <Val
                  key="1"
                  v={
                    sub.last_seen_mcc
                      ? `${sub.last_seen_mcc}-${sub.last_seen_mnc ?? ""}`
                      : ""
                  }
                />,
              ],
              ["TAC", <Val key="2" v={sub.last_seen_tac} />],
              ["eNodeB ID", <Val key="3" v={sub.last_seen_enodeb_id} />],
              ["Cell ID", <Val key="4" v={sub.last_seen_cell_id} />],
              ["ECI", <Val key="5" v={sub.last_seen_eci} />],
              [
                "Updated",
                <When key="6" ts={sub.last_location_update_timestamp} />,
              ],
            ]}
          />
        </Card>
      </div>

      <Card>
        <CardHeader
          title="PDN sessions"
          description="Sessions reported to the HSS over Gx."
        />
        {s.serving_apns.length ? (
          <Table>
            <thead>
              <tr>
                <Th>APN</Th>
                <Th>UE address</Th>
                <Th>PGW</Th>
                <Th>Since</Th>
                <Th>PCRF session</Th>
              </tr>
            </thead>
            <tbody>
              {s.serving_apns.map((x) => (
                <tr key={x.serving_apn_id}>
                  <Td className="mono">{x.apn ?? x.apn_id}</Td>
                  <Td className="mono">
                    {x.subscriber_routing ?? "—"}{" "}
                    <span className="text-fg-subtle">
                      {ipVersion(x.ip_version)}
                    </span>
                  </Td>
                  <Td className="mono text-[12px]">
                    {x.serving_pgw ?? "—"}
                    {x.serving_pgw_realm && (
                      <p className="text-fg-subtle">{x.serving_pgw_realm}</p>
                    )}
                  </Td>
                  <Td className="text-[12.5px]">
                    {fmtTime(x.serving_pgw_timestamp)}
                  </Td>
                  <Td className="mono text-[12px] break-all">
                    {x.pcrf_session_id ?? "—"}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        ) : (
          <p className="px-4 py-3 text-sm text-fg-muted">
            No sessions reported.
          </p>
        )}
        {s.static_ips.length > 0 && (
          <>
            <p className="label-caps border-t border-line px-4 pt-3 pb-1">
              Static UE addresses
            </p>
            <Table>
              <thead>
                <tr>
                  <Th>APN</Th>
                  <Th>IP version</Th>
                  <Th>Address</Th>
                </tr>
              </thead>
              <tbody>
                {s.static_ips.map((x) => (
                  <tr key={x.subscriber_routing_id}>
                    <Td className="mono">{x.apn ?? x.apn_id}</Td>
                    <Td>{ipVersion(x.ip_version)}</Td>
                    <Td className="mono">{x.ip_address ?? "—"}</Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </>
        )}
      </Card>
    </div>
  );
}

function APNTable({ apns, defaultID }: { apns: APN[]; defaultID: number }) {
  if (!apns.length) return null;
  return (
    <div className="border-t border-line">
      <Table>
        <thead>
          <tr>
            <Th>APN</Th>
            <Th>QoS</Th>
            <Th>APN-AMBR</Th>
            <Th>IP</Th>
          </tr>
        </thead>
        <tbody>
          {apns.map((a) => (
            <tr key={a.apn_id}>
              <Td className="mono">
                {a.apn}
                {a.apn_id === defaultID && (
                  <Badge tone="accent" className="ml-2">
                    default
                  </Badge>
                )}
              </Td>
              <Td className="text-[12.5px]">{apnQoS(a)}</Td>
              <Td className="text-[12.5px]">
                ↓ {fmtRate(a.apn_ambr_dl)} · ↑ {fmtRate(a.apn_ambr_ul)}
              </Td>
              <Td className="text-[12.5px]">{ipVersion(a.ip_version)}</Td>
            </tr>
          ))}
        </tbody>
      </Table>
    </div>
  );
}

function RuleTable({
  rules,
  picked,
  onToggle,
}: {
  rules: Rule[];
  picked?: number[];
  onToggle?: (id: number) => void;
}) {
  return (
    <div
      className={cn(
        picked
          ? "overflow-hidden rounded-md border border-line"
          : "border-t border-line",
      )}
    >
      <Table>
        <thead>
          <tr>
            {picked && <Th className="w-20">Applies</Th>}
            <Th>Network</Th>
            <Th>PLMN</Th>
            <Th>Rule</Th>
            <Th>State</Th>
          </tr>
        </thead>
        <tbody>
          {rules.map((r) => (
            <tr key={r.roaming_rule_id}>
              {picked && (
                <Td>
                  <input
                    type="checkbox"
                    aria-label={`Apply rule ${r.roaming_rule_id}`}
                    checked={picked.includes(r.roaming_rule_id)}
                    onChange={() => onToggle?.(r.roaming_rule_id)}
                  />
                </Td>
              )}
              <Td>{r.network_name ?? `network ${r.roaming_network_id}`}</Td>
              <Td className="mono">
                {r.mcc ?? "?"}-{r.mnc ?? "?"}
              </Td>
              <Td>
                {(r.allow ?? true) ? (
                  <Badge tone="ok">allow</Badge>
                ) : (
                  <Badge tone="err">deny</Badge>
                )}
              </Td>
              <Td className="text-[12.5px] text-fg-muted">
                {(r.enabled ?? true) ? "enabled" : "disabled"}
              </Td>
            </tr>
          ))}
        </tbody>
      </Table>
    </div>
  );
}

/* ---------- IMS ---------- */

type IdentityForm = { msisdn: string; extra: string };
type ProfileForm = {
  ifc_path: string;
  sh_template_path: string;
  xcap_profile: string;
  sh_profile: string;
};

const splitList = (v: string) =>
  v
    .split(/[\s,]+/)
    .map((m) => m.replace(/^\+/, ""))
    .filter(Boolean);

function TemplateSelect({
  value,
  options,
  fallback,
  onChange,
}: {
  value: string;
  options: Schemas["TemplateFile"][];
  fallback: string;
  onChange: (v: string) => void;
}) {
  const paths = options.map((o) => o.path);
  const extra = [value, fallback].filter(
    (p, i, a) => p && !paths.includes(p) && a.indexOf(p) === i,
  );
  return (
    <Select
      className="mono w-full"
      value={value}
      onChange={(e) => onChange(e.target.value)}
    >
      {options.map((o) => (
        <option key={o.path} value={o.path}>
          {o.path}
          {o.path === fallback ? " (default)" : ""}
        </option>
      ))}
      {extra.map((p) => (
        <option key={p} value={p}>
          {p} (not found)
        </option>
      ))}
    </Select>
  );
}

function IMSTab({
  s,
  opts,
  writable,
  domain,
}: {
  s: Detail;
  opts?: Options;
  writable: boolean;
  domain?: string;
}) {
  const ims = s.ims;
  if (!ims) {
    return (
      <Callout tone="warn">
        pyHSS has no IMS subscriber record for this IMSI. Delete and re-add the
        subscriber to create one.
      </Callout>
    );
  }
  const ifcDefault = opts?.default_ifc ?? "pyhss/default_ifc.xml";
  const shDefault =
    opts?.default_sh_template ?? "pyhss/default_sh_user_data.xml";
  const ifcPresent =
    !opts || opts.ifc_templates.some((t) => t.path === ims.ifc_path);

  return (
    <div className="space-y-4">
      <Section<IdentityForm>
        imsi={s.imsi}
        title="Public identities"
        description="The numbers the subscriber is reachable on."
        writable={writable}
        from={() => ({ msisdn: s.msisdn, extra: s.extra_msisdns.join(", ") })}
        toBody={(changed, f) => ({
          ...(changed.includes("msisdn") && {
            msisdn: f.msisdn.replace(/^\+/, ""),
          }),
          ...(changed.includes("extra") && {
            extra_msisdns: splitList(f.extra),
          }),
        })}
        invalid={(f) =>
          [f.msisdn, ...splitList(f.extra)].some(
            (m) => !/^\+?\d{1,14}$/.test(m),
          )
            ? "MSISDNs are 1–14 digits in international format"
            : undefined
        }
        view={
          <KV
            items={[
              ["MSISDN", <Val key="1" v={s.msisdn} />],
              [
                "Additional MSISDNs",
                s.extra_msisdns.length ? (
                  <span key="2" className="mono">
                    {s.extra_msisdns.join(", ")}
                  </span>
                ) : (
                  <Val key="2" v="" />
                ),
              ],
              ...(domain
                ? ([
                    ["IMPI", <Val key="3" v={`${s.imsi}@${domain}`} />],
                    [
                      "IMPUs (default iFC)",
                      <span key="4" className="mono text-[12.5px]">
                        sip:{s.msisdn}@{domain}
                        <br />
                        tel:{s.msisdn}
                        <br />
                        sip:{s.imsi}@{domain}
                      </span>,
                    ],
                  ] as [string, ReactNode][])
                : []),
            ]}
          />
        }
        form={(f, set) => (
          <div className="grid gap-4 sm:grid-cols-2">
            <Field
              label="MSISDN"
              hint="International format without +, at most 14 digits"
            >
              <Input
                className="mono"
                inputMode="tel"
                maxLength={15}
                value={f.msisdn}
                onChange={(e) =>
                  set({ msisdn: e.target.value.replace(/[^\d+]/g, "") })
                }
              />
            </Field>
            <Field label="Additional MSISDNs" hint="Comma-separated">
              <Input
                className="mono"
                value={f.extra}
                onChange={(e) => set({ extra: e.target.value })}
              />
            </Field>
          </div>
        )}
      />

      <Section<ProfileForm>
        imsi={s.imsi}
        title="Service profile"
        description="What the HSS sends the S-CSCF (Cx) and application servers (Sh)."
        writable={writable}
        from={() => ({
          ifc_path: ims.ifc_path ?? "",
          sh_template_path: ims.sh_template_path ?? "",
          xcap_profile: ims.xcap_profile ?? "",
          sh_profile: ims.sh_profile ?? "",
        })}
        toBody={(changed, f) => pick(changed, f)}
        view={
          <KV
            items={[
              [
                "iFC template",
                <span key="1" className="inline-flex items-center gap-2">
                  <Val v={ims.ifc_path} />
                  {ims.ifc_path === ifcDefault && <Badge>default</Badge>}
                  {!ifcPresent && <Badge tone="err">file not found</Badge>}
                </span>,
              ],
              ["Sh template", <Val key="2" v={ims.sh_template_path} />],
              [
                "XCAP profile",
                ims.xcap_profile ? (
                  <pre
                    key="3"
                    className="max-h-64 overflow-auto rounded-md border border-line bg-surface-2 p-2 text-[12px]"
                  >
                    {ims.xcap_profile}
                  </pre>
                ) : (
                  <Val key="3" v="" />
                ),
              ],
              ...(ims.sh_profile
                ? ([
                    [
                      "Sh profile (deprecated)",
                      <pre
                        key="4"
                        className="max-h-64 overflow-auto rounded-md border border-line bg-surface-2 p-2 text-[12px]"
                      >
                        {ims.sh_profile}
                      </pre>,
                    ],
                  ] as [string, ReactNode][])
                : []),
            ]}
          />
        }
        form={(f, set) => (
          <div className="grid gap-4">
            <div className="grid gap-4 sm:grid-cols-2">
              <Field
                label="iFC template"
                hint="Initial filter criteria sent to the S-CSCF; files in /opt/pyhss"
              >
                <TemplateSelect
                  value={f.ifc_path}
                  options={opts?.ifc_templates ?? []}
                  fallback={ifcDefault}
                  onChange={(ifc_path) => set({ ifc_path })}
                />
              </Field>
              <Field
                label="Sh template"
                hint="Stored by pyHSS 2.0.2; its Sh answers use the site-wide template"
              >
                <TemplateSelect
                  value={f.sh_template_path}
                  options={opts?.sh_templates ?? []}
                  fallback={shDefault}
                  onChange={(sh_template_path) => set({ sh_template_path })}
                />
              </Field>
            </div>
            <Field
              label="XCAP profile"
              hint="Sh user data XML (supplementary services). pyHSS also writes it when an AS sends an Sh profile update. Empty clears it."
            >
              <Textarea
                className="mono min-h-40 text-[12.5px]"
                spellCheck={false}
                value={f.xcap_profile}
                onChange={(e) => set({ xcap_profile: e.target.value })}
              />
            </Field>
            {(ims.sh_profile || f.sh_profile) && (
              <Field
                label="Sh profile (deprecated)"
                hint="While set, pyHSS reads it instead of the XCAP profile. Empty clears it."
              >
                <Textarea
                  className="mono min-h-32 text-[12.5px]"
                  spellCheck={false}
                  value={f.sh_profile}
                  onChange={(e) => set({ sh_profile: e.target.value })}
                />
              </Field>
            )}
          </div>
        )}
      />

      <Card>
        <CardHeader
          title="Registration"
          description="As last reported to the HSS over Cx and Rx."
        />
        <div className="grid sm:grid-cols-2">
          <KV
            items={[
              ["S-CSCF", <Val key="1" v={ims.scscf} />],
              ["Realm", <Val key="2" v={ims.scscf_realm} />],
              ["Diameter peer", <Val key="3" v={ims.scscf_peer} />],
              ["Since", <When key="4" ts={ims.scscf_timestamp} />],
            ]}
          />
          <KV
            items={[
              ["P-CSCF", <Val key="1" v={ims.pcscf} />],
              ["Realm", <Val key="2" v={ims.pcscf_realm} />],
              ["Diameter peer", <Val key="3" v={ims.pcscf_peer} />],
              ["Since", <When key="4" ts={ims.pcscf_timestamp} />],
              ["Active session", <Val key="5" v={ims.pcscf_active_session} />],
            ]}
          />
        </div>
      </Card>
      <AccessCard s={s} />
    </div>
  );
}

/* ---------- advanced ---------- */

function AdvancedTab({ s }: { s: Detail }) {
  const json = JSON.stringify(
    {
      auc: s.auc,
      secrets_set: s.secrets,
      subscriber: s.subscriber,
      ims_subscriber: s.ims ?? null,
      serving_apns: s.serving_apns,
      static_ips: s.static_ips,
    },
    null,
    2,
  );
  return (
    <div className="space-y-3">
      <p className="text-sm text-fg-muted">
        Every column pyHSS stores for this subscriber, read-only. Key material
        is never read: <span className="mono">secrets_set</span> only says which
        values are set.
      </p>
      <Card className="h-[65vh] overflow-hidden">
        <Suspense
          fallback={
            <div className="grid h-full place-items-center">
              <Spinner />
            </div>
          }
        >
          <CodeEditor
            value={json}
            language="json"
            readOnly
            path={`subscriber-${s.imsi}.json`}
          />
        </Suspense>
      </Card>
    </div>
  );
}
