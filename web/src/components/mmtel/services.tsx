// A subscriber's supplementary services (MMTel, ADR-0029): the same
// simservs document the phone reads and changes over Ut, shown as a form,
// as XML, and as a history of who changed what.
import { lazy, Suspense, useEffect, useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  Ban,
  BellOff,
  FileCode2,
  History,
  KeyRound,
  ListChecks,
  PhoneForwarded,
  RotateCcw,
  Save,
  Smartphone,
  Undo2,
  UserRoundSearch,
} from "lucide-react";
import { api, ApiError, unwrap, type Schemas } from "@/lib/api";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Confirm,
  Dialog,
  Empty,
  ErrorBox,
  Field,
  Input,
  Segmented,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { TestCallCard } from "@/components/mmtel/testcall";

const CodeEditor = lazy(() =>
  import("@/components/monaco/editors").then((m) => ({
    default: m.CodeEditor,
  })),
);
const DiffViewer = lazy(() =>
  import("@/components/monaco/editors").then((m) => ({
    default: m.DiffViewer,
  })),
);

type Services = Schemas["SubscriberServices"];
type Form = Schemas["Form"];
type Forward = Schemas["Forward"];
type Version = Schemas["ServicesVersion"];

/** Service element names (TS 24.623) with what the GUI calls them. */
export const serviceNames: { key: string; label: string; hint: string }[] = [
  {
    key: "communication-diversion",
    label: "Call forwarding",
    hint: "CDIV, TS 24.604",
  },
  {
    key: "incoming-communication-barring",
    label: "Incoming call barring",
    hint: "ICB and anonymous call rejection, TS 24.611",
  },
  {
    key: "outgoing-communication-barring",
    label: "Outgoing call barring",
    hint: "OCB, TS 24.611",
  },
  {
    key: "originating-identity-presentation",
    label: "Caller ID shown (OIP)",
    hint: "TS 24.607",
  },
  {
    key: "originating-identity-presentation-restriction",
    label: "Caller ID restriction (OIR/CLIR)",
    hint: "TS 24.607",
  },
  {
    key: "terminating-identity-presentation",
    label: "Connected number shown (TIP)",
    hint: "TS 24.608",
  },
  {
    key: "terminating-identity-presentation-restriction",
    label: "Connected number hidden (TIR)",
    hint: "TS 24.608",
  },
  {
    key: "communication-waiting",
    label: "Call waiting",
    hint: "Kept by the phone, TS 24.615",
  },
];

const forwards: {
  key: "cfu" | "cfb" | "cfnr" | "cfnrc" | "cfnl";
  label: string;
  hint: string;
}[] = [
  {
    key: "cfu",
    label: "Always (CFU)",
    hint: "Every call is forwarded; the phone does not ring",
  },
  {
    key: "cfb",
    label: "When busy (CFB)",
    hint: "The phone answers busy (486) or the user rejects the call",
  },
  {
    key: "cfnr",
    label: "No answer (CFNRy)",
    hint: "The phone rings for the no-reply time without being answered",
  },
  {
    key: "cfnrc",
    label: "Not reachable (CFNRc)",
    hint: "The phone is registered but does not respond",
  },
  {
    key: "cfnl",
    label: "Not registered (CFNL)",
    hint: "The phone is not registered (off, no coverage)",
  },
];

const sourceLabel: Record<
  string,
  { label: string; tone: "info" | "accent" | "neutral" | "ok" }
> = {
  ut: { label: "Phone (Ut)", tone: "ok" },
  gui: { label: "EasyIMS", tone: "accent" },
  provision: { label: "Provisioned", tone: "neutral" },
  rollback: { label: "Rollback", tone: "info" },
  code: { label: "Dialled code", tone: "ok" },
  restore: { label: "Restored from backup", tone: "info" },
};

const keyOf = (f: Form) => JSON.stringify(f);

export function ServicesTab({
  imsi,
  writable,
}: {
  imsi: string;
  writable: boolean;
}) {
  const q = useQuery({
    queryKey: ["subscriber-services", imsi],
    queryFn: () =>
      unwrap(
        api.GET("/subscribers/{imsi}/services", { params: { path: { imsi } } }),
      ),
    retry: (n, e) => !(e instanceof ApiError && e.status < 500) && n < 2,
  });
  const [view, setView] = useState<"settings" | "xml" | "history">("settings");

  if (q.error instanceof ApiError && q.error.status === 409) {
    return (
      <Callout tone="info" title="MMTel services are not deployed">
        {q.error.detail}{" "}
        <Link to="/mmtel" className="text-accent hover:underline">
          Open MMTel settings
        </Link>
      </Callout>
    );
  }
  if (q.error) return <ErrorBox error={q.error} />;
  if (!q.data) return <Spinner />;
  const s = q.data;
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Segmented
          value={view}
          onChange={setView}
          options={[
            {
              value: "settings",
              label: (
                <>
                  <ListChecks className="size-3.5" /> Settings
                </>
              ),
            },
            {
              value: "xml",
              label: (
                <>
                  <FileCode2 className="size-3.5" /> XML
                </>
              ),
            },
            {
              value: "history",
              label: (
                <>
                  <History className="size-3.5" /> History
                </>
              ),
            },
          ]}
        />
        <div className="flex flex-wrap items-center gap-2 text-[12px] text-fg-muted">
          {s.exists ? (
            <>
              <Badge tone="ok">version {s.version}</Badge>
              <span>
                changed {fmtRelative(s.updated_at)} by{" "}
                <span className="mono">{s.updated_by}</span>
              </span>
            </>
          ) : (
            <Badge>defaults, not saved yet</Badge>
          )}
        </div>
      </div>
      {view === "settings" && (
        <SettingsView s={s} imsi={imsi} writable={writable} />
      )}
      {view === "xml" && <XMLView s={s} imsi={imsi} writable={writable} />}
      {view === "history" && (
        <HistoryView s={s} imsi={imsi} writable={writable} />
      )}
    </div>
  );
}

function useSaved(imsi: string) {
  const qc = useQueryClient();
  return (d: Services) => {
    qc.setQueryData(["subscriber-services", imsi], d);
    void qc.invalidateQueries({
      queryKey: ["subscriber-services-history", imsi],
    });
  };
}

/* ---------- Settings (form) ---------- */

function SettingsView({
  s,
  imsi,
  writable,
}: {
  s: Services;
  imsi: string;
  writable: boolean;
}) {
  const [work, setWork] = useState<Form>(s.form);
  const [base, setBase] = useState(keyOf(s.form));
  useEffect(() => {
    setWork(s.form);
    setBase(keyOf(s.form));
  }, [s.form, s.version]);
  const dirty = keyOf(work) !== base;
  const saved = useSaved(imsi);
  const save = useMutation({
    mutationFn: (f: Form) =>
      unwrap(
        api.PUT("/subscribers/{imsi}/services", {
          params: { path: { imsi } },
          body: { form: f, expect: s.exists ? s.version : 0 },
        }),
      ),
    onSuccess: (d) => {
      saved(d);
      toast.success(
        "Saved: the phone sees the change on its next Ut read, calls use it at once.",
      );
    },
  });
  const dnd = useMutation({
    mutationFn: (on: boolean) =>
      unwrap(
        api.PUT("/subscribers/{imsi}/services/dnd", {
          params: { path: { imsi } },
          body: { on, expect: s.exists ? s.version : 0 },
        }),
      ),
    onSuccess: saved,
  });
  const set = (fn: (f: Form) => void) =>
    setWork((cur) => {
      const n = structuredClone(cur);
      fn(n);
      return n;
    });
  const has = (svc: string) => work.provisioned.includes(svc);
  const ro = !writable;

  return (
    <div className="space-y-4">
      <ErrorBox error={save.error ?? dnd.error} />
      <Card>
        <CardHeader
          title={
            <span className="inline-flex items-center gap-2">
              <BellOff className="size-4" /> Do Not Disturb
            </span>
          }
          description="Refuses every call to this subscriber with the network's Do Not Disturb response. Not part of the phone's settings: only EasyIMS changes it."
          actions={
            <Switch
              checked={s.dnd}
              disabled={ro || dnd.isPending || dirty}
              onCheckedChange={(v) => dnd.mutate(v)}
              label="Do Not Disturb"
            />
          }
        />
      </Card>

      <fieldset disabled={ro} className="min-w-0 space-y-4">
        <Card>
          <CardHeader
            title={
              <span className="inline-flex items-center gap-2">
                <PhoneForwarded className="size-4" /> Call forwarding
              </span>
            }
            description="The phone's call forwarding menu changes these over Ut. A target is a number (national or with +) or a SIP URI."
            actions={
              has("communication-diversion") && (
                <Switch
                  checked={work.cdiv_active}
                  disabled={ro}
                  onCheckedChange={(v) => set((f) => void (f.cdiv_active = v))}
                  label="Call forwarding"
                />
              )
            }
          />
          {has("communication-diversion") ? (
            <div className="space-y-3 px-4 py-3">
              {forwards.map((fw) => (
                <ForwardRow
                  key={fw.key}
                  label={fw.label}
                  hint={fw.hint}
                  value={work[fw.key]}
                  disabled={ro || !work.cdiv_active}
                  onChange={(v) => set((f) => void (f[fw.key] = v))}
                />
              ))}
              <div className="max-w-[220px]">
                <Field
                  label="No-reply time (seconds)"
                  hint="5–180; ringing before CFNRy forwards"
                >
                  <Input
                    type="number"
                    min={5}
                    max={180}
                    value={work.no_reply_timer}
                    onChange={(e) =>
                      set(
                        (f) => void (f.no_reply_timer = Number(e.target.value)),
                      )
                    }
                  />
                </Field>
              </div>
            </div>
          ) : (
            <NotProvisioned />
          )}
        </Card>

        <Card>
          <CardHeader
            title={
              <span className="inline-flex items-center gap-2">
                <Ban className="size-4" /> Call barring
              </span>
            }
            description="Barred calls are refused with 603 Decline (anonymous callers with 433). Emergency numbers are never barred."
          />
          <div className="grid gap-x-8 gap-y-3 px-4 py-3 md:grid-cols-2">
            <div className="space-y-2.5">
              <Toggle
                label="Incoming barring on"
                checked={work.icb_active}
                disabled={!has("incoming-communication-barring")}
                onChange={(v) => set((f) => void (f.icb_active = v))}
                strong
              />
              <Toggle
                label="Bar all incoming calls (BAIC)"
                checked={work.baic}
                disabled={
                  !has("incoming-communication-barring") || !work.icb_active
                }
                onChange={(v) => set((f) => void (f.baic = v))}
              />
              <Toggle
                label="Reject anonymous callers (ACR)"
                checked={work.acr}
                disabled={
                  !has("incoming-communication-barring") || !work.icb_active
                }
                onChange={(v) => set((f) => void (f.acr = v))}
              />
              {!has("incoming-communication-barring") && (
                <NotProvisioned inline />
              )}
            </div>
            <div className="space-y-2.5">
              <Toggle
                label="Outgoing barring on"
                checked={work.ocb_active}
                disabled={!has("outgoing-communication-barring")}
                onChange={(v) => set((f) => void (f.ocb_active = v))}
                strong
              />
              <Toggle
                label="Bar all outgoing calls (BAOC)"
                checked={work.baoc}
                disabled={
                  !has("outgoing-communication-barring") || !work.ocb_active
                }
                onChange={(v) => set((f) => void (f.baoc = v))}
              />
              <Toggle
                label="Bar international calls (BOIC)"
                checked={work.boic}
                disabled={
                  !has("outgoing-communication-barring") || !work.ocb_active
                }
                onChange={(v) => set((f) => void (f.boic = v))}
              />
              <Toggle
                label="Bar international except home country (BOIC-exHC)"
                checked={work.boic_exhc}
                disabled={
                  !has("outgoing-communication-barring") || !work.ocb_active
                }
                onChange={(v) => set((f) => void (f.boic_exhc = v))}
              />
              {!has("outgoing-communication-barring") && (
                <NotProvisioned inline />
              )}
            </div>
          </div>
        </Card>

        <Card>
          <CardHeader
            title={
              <span className="inline-flex items-center gap-2">
                <UserRoundSearch className="size-4" /> Caller ID and call
                waiting
              </span>
            }
          />
          <div className="grid gap-x-8 gap-y-3 px-4 py-3 md:grid-cols-2">
            <div className="space-y-2.5">
              <Field
                label="Own number on outgoing calls (OIR/CLIR)"
                hint="The phone can still show or hide it for a single call (for example with *31# or #31# before the number)"
              >
                <Select
                  value={work.oir}
                  disabled={
                    !has("originating-identity-presentation-restriction")
                  }
                  onChange={(e) =>
                    set((f) => void (f.oir = e.target.value as Form["oir"]))
                  }
                >
                  <option value="off">Service off (always shown)</option>
                  <option value="not-restricted">Shown by default</option>
                  <option value="restricted">Hidden by default</option>
                </Select>
              </Field>
              <Toggle
                label="Show callers' numbers (OIP)"
                checked={work.oip}
                disabled={!has("originating-identity-presentation")}
                onChange={(v) => set((f) => void (f.oip = v))}
              />
            </div>
            <div className="space-y-2.5">
              <Toggle
                label="Show the answering party's number (TIP)"
                checked={work.tip}
                disabled={!has("terminating-identity-presentation")}
                onChange={(v) => set((f) => void (f.tip = v))}
              />
              <Toggle
                label="Hide own number when answering (TIR)"
                checked={work.tir}
                disabled={!has("terminating-identity-presentation-restriction")}
                onChange={(v) => set((f) => void (f.tir = v))}
              />
              <Toggle
                label="Call waiting (the phone applies it)"
                checked={work.cw}
                disabled={!has("communication-waiting")}
                onChange={(v) => set((f) => void (f.cw = v))}
              />
            </div>
          </div>
        </Card>

        {work.other.length > 0 && (
          <Card>
            <CardHeader
              title="Other rules"
              description="Rules the phone or the XML editor added that are not one of the standard ones; edit them in XML."
            />
            <ul className="list-disc space-y-1 px-8 py-3 text-[13px]">
              {work.other.map((o) => (
                <li key={o}>{o}</li>
              ))}
            </ul>
          </Card>
        )}

        <Card>
          <CardHeader
            title="Services this subscriber has"
            description="Phones cannot add or remove services, only change them. A service removed here disappears from the phone's menu on its next Ut read."
          />
          <div className="grid gap-2 px-4 py-3 md:grid-cols-2">
            {serviceNames.map((n) => (
              <label key={n.key} className="flex items-start gap-2 text-[13px]">
                <input
                  type="checkbox"
                  className="mt-0.5"
                  checked={has(n.key)}
                  onChange={(e) =>
                    set((f) => {
                      const on = e.target.checked;
                      const list = serviceNames
                        .map((x) => x.key)
                        .filter((k) =>
                          k === n.key ? on : f.provisioned.includes(k),
                        );
                      f.provisioned = list;
                    })
                  }
                />
                <span>
                  {n.label}
                  <span className="block text-[11.5px] text-fg-subtle">
                    {n.hint}
                  </span>
                </span>
              </label>
            ))}
          </div>
        </Card>
      </fieldset>

      {writable && (
        <div className="sticky bottom-0 flex items-center justify-end gap-2 border-t border-line bg-surface/90 py-2 backdrop-blur">
          {dirty && <Badge tone="warn">unsaved changes</Badge>}
          <Button
            variant="ghost"
            size="sm"
            disabled={!dirty}
            onClick={() => setWork(s.form)}
          >
            <Undo2 className="size-3.5" /> Discard
          </Button>
          <Button
            variant="primary"
            size="sm"
            disabled={!dirty}
            loading={save.isPending}
            onClick={() => save.mutate(work)}
          >
            <Save className="size-3.5" /> Save
          </Button>
        </div>
      )}

      <UtCard s={s} imsi={imsi} writable={writable} />
      <TestCallCard imsi={imsi} msisdn={s.msisdn} exists={s.exists} />
    </div>
  );
}

function NotProvisioned({ inline }: { inline?: boolean }) {
  return (
    <p className={cn("text-[12.5px] text-fg-muted", !inline && "px-4 py-3")}>
      This subscriber does not have this service (see "Services this subscriber
      has" below).
    </p>
  );
}

function Toggle({
  label,
  checked,
  disabled,
  onChange,
  strong,
}: {
  label: string;
  checked: boolean;
  disabled?: boolean;
  onChange: (v: boolean) => void;
  strong?: boolean;
}) {
  return (
    <div
      className={cn(
        "flex items-center justify-between gap-3 text-[13px]",
        disabled && "opacity-60",
      )}
    >
      <span className={cn(strong && "font-medium")}>{label}</span>
      <Switch
        checked={checked}
        disabled={disabled}
        onCheckedChange={onChange}
        label={label}
      />
    </div>
  );
}

function ForwardRow({
  label,
  hint,
  value,
  disabled,
  onChange,
}: {
  label: string;
  hint: string;
  value: Forward;
  disabled?: boolean;
  onChange: (v: Forward) => void;
}) {
  return (
    <div
      className={cn(
        "grid items-center gap-3 md:grid-cols-[240px_1fr_auto]",
        disabled && "opacity-60",
      )}
    >
      <div>
        <div className="text-[13px] font-medium">{label}</div>
        <div className="text-[11.5px] text-fg-subtle">{hint}</div>
      </div>
      <Input
        placeholder="Forward to, e.g. +15551234567"
        value={value.target}
        disabled={disabled}
        onChange={(e) => onChange({ ...value, target: e.target.value })}
        className="mono"
      />
      <Switch
        checked={value.active}
        disabled={disabled || (!value.active && value.target.trim() === "")}
        onCheckedChange={(v) => onChange({ ...value, active: v })}
        label={label}
      />
    </div>
  );
}

/* ---------- Ut access ---------- */

function UtCard({
  s,
  imsi,
  writable,
}: {
  s: Services;
  imsi: string;
  writable: boolean;
}) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [pw, setPw] = useState("");
  const setPassword = useMutation({
    mutationFn: (password: string) =>
      unwrap(
        api.PUT("/subscribers/{imsi}/services/ut-password", {
          params: { path: { imsi } },
          body: { password },
        }),
      ),
    onSuccess: (_d, password) => {
      setOpen(false);
      setPw("");
      void qc.invalidateQueries({ queryKey: ["subscriber-services", imsi] });
      toast.success(password ? "Ut password set." : "Ut password removed.");
    },
  });
  return (
    <Card>
      <CardHeader
        title={
          <span className="inline-flex items-center gap-2">
            <Smartphone className="size-4" /> Ut access
          </span>
        }
        description="A phone may read and change these settings over Ut from an address it registered from. A Ut password (HTTP Digest) also lets it in from other addresses, for phones that use Ut over the internet APN."
        actions={
          writable && (
            <>
              {s.has_ut_password && (
                <Button
                  variant="ghost"
                  size="sm"
                  loading={setPassword.isPending}
                  onClick={() => setPassword.mutate("")}
                >
                  Remove password
                </Button>
              )}
              <Button variant="outline" size="sm" onClick={() => setOpen(true)}>
                <KeyRound className="size-3.5" />{" "}
                {s.has_ut_password ? "Change password" : "Set password"}
              </Button>
            </>
          )
        }
      />
      <div className="space-y-3 px-4 py-3 text-[13px]">
        <div className="flex flex-wrap gap-x-8 gap-y-1">
          <span>
            Password:{" "}
            {s.has_ut_password ? (
              <Badge tone="ok">set</Badge>
            ) : (
              <Badge>none</Badge>
            )}
          </span>
          <span>
            Last Ut request:{" "}
            {s.last_ut_at ? (
              <>
                {fmtRelative(s.last_ut_at)} from{" "}
                <span className="mono">{s.last_ut_ip}</span>
                {s.last_ut_agent && (
                  <span className="text-fg-muted"> ({s.last_ut_agent})</span>
                )}
              </>
            ) : (
              <span className="text-fg-muted">never</span>
            )}
          </span>
        </div>
        {s.bindings.length > 0 ? (
          <Table>
            <thead>
              <tr>
                <Th>Registered from</Th>
                <Th>Identity</Th>
                <Th>Until</Th>
              </tr>
            </thead>
            <tbody>
              {s.bindings.map((b) => (
                <tr key={b.address + b.impu}>
                  <Td className="mono">{b.address}</Td>
                  <Td className="mono">{b.impu}</Td>
                  <Td>{fmtTime(b.expires)}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        ) : (
          <p className="text-fg-muted">
            No registered address is known: the phone is not registered, or the
            TAS has not seen its registration yet.
          </p>
        )}
      </div>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title="Ut password"
        description="Stored only as a hash. Enter the same password on the phone (Ut/XCAP settings), with the IMSI or MSISDN as the user name."
        footer={
          <>
            <Button variant="ghost" size="sm" onClick={() => setOpen(false)}>
              Cancel
            </Button>
            <Button
              variant="primary"
              size="sm"
              disabled={pw.length < 8}
              loading={setPassword.isPending}
              onClick={() => setPassword.mutate(pw)}
            >
              Set password
            </Button>
          </>
        }
      >
        <ErrorBox error={setPassword.error} className="mb-3" />
        <Field label="Password" hint="8–128 characters">
          <Input
            type="password"
            autoComplete="new-password"
            value={pw}
            onChange={(e) => setPw(e.target.value)}
          />
        </Field>
      </Dialog>
    </Card>
  );
}

/* ---------- XML ---------- */

function XMLView({
  s,
  imsi,
  writable,
}: {
  s: Services;
  imsi: string;
  writable: boolean;
}) {
  const [text, setText] = useState(s.xml);
  useEffect(() => setText(s.xml), [s.xml]);
  const saved = useSaved(imsi);
  const save = useMutation({
    mutationFn: (xml: string) =>
      unwrap(
        api.PUT("/subscribers/{imsi}/services/xml", {
          params: { path: { imsi } },
          body: { xml, expect: s.exists ? s.version : 0 },
        }),
      ),
    onSuccess: (d) => {
      saved(d);
      toast.success("Saved.");
    },
  });
  const dirty = text !== s.xml;
  return (
    <div className="space-y-3">
      <p className="text-sm text-fg-muted">
        The simservs document (TS 24.623) exactly as the phone reads it over Ut.
        Saving checks it against the same rules as a phone's change, except that
        services may be added or removed here.
      </p>
      <ErrorBox error={save.error} />
      <Card className="h-[60vh] overflow-hidden">
        <Suspense
          fallback={
            <div className="grid h-full place-items-center">
              <Spinner />
            </div>
          }
        >
          <CodeEditor
            value={text}
            language="xml"
            readOnly={!writable}
            onChange={setText}
            onSave={() => dirty && save.mutate(text)}
            path={`simservs-${imsi}.xml`}
          />
        </Suspense>
      </Card>
      {writable && (
        <div className="flex justify-end gap-2">
          <Button
            variant="ghost"
            size="sm"
            disabled={!dirty}
            onClick={() => setText(s.xml)}
          >
            <Undo2 className="size-3.5" /> Discard
          </Button>
          <Button
            variant="primary"
            size="sm"
            disabled={!dirty}
            loading={save.isPending}
            onClick={() => save.mutate(text)}
          >
            <Save className="size-3.5" /> Save XML
          </Button>
        </div>
      )}
    </div>
  );
}

/* ---------- History ---------- */

function HistoryView({
  s,
  imsi,
  writable,
}: {
  s: Services;
  imsi: string;
  writable: boolean;
}) {
  const q = useQuery({
    queryKey: ["subscriber-services-history", imsi],
    queryFn: () =>
      unwrap(
        api.GET("/subscribers/{imsi}/services/history", {
          params: { path: { imsi } },
        }),
      ),
  });
  const saved = useSaved(imsi);
  const [show, setShow] = useState<Version>();
  const [restore, setRestore] = useState<Version>();
  const rollback = useMutation({
    mutationFn: (v: number) =>
      unwrap(
        api.POST("/subscribers/{imsi}/services/rollback", {
          params: { path: { imsi } },
          body: { version: v, expect: s.version },
        }),
      ),
    onSuccess: (d) => {
      setRestore(undefined);
      saved(d);
      toast.success(`Restored as version ${d.version}.`);
    },
  });
  const items = useMemo(() => q.data?.items ?? [], [q.data]);
  if (q.error) return <ErrorBox error={q.error} />;
  if (!q.data) return <Spinner />;
  if (items.length === 0)
    return (
      <Card>
        <Empty icon={<History className="size-6" />} title="No changes yet">
          Changes from the phone (Ut or a dialled code), from EasyIMS and from
          provisioning are listed here, the last 50 kept.
        </Empty>
      </Card>
    );
  return (
    <Card>
      <ErrorBox error={rollback.error} className="m-3" />
      <Table>
        <thead>
          <tr>
            <Th>Version</Th>
            <Th>When</Th>
            <Th>By</Th>
            <Th>Change</Th>
            <Th />
          </tr>
        </thead>
        <tbody>
          {items.map((v) => {
            const src = sourceLabel[v.source] ?? {
              label: v.source,
              tone: "neutral" as const,
            };
            return (
              <tr key={v.version}>
                <Td className="tabular-nums">{v.version}</Td>
                <Td title={fmtTime(v.created_at)}>
                  {fmtRelative(v.created_at)}
                </Td>
                <Td>
                  <Badge tone={src.tone}>{src.label}</Badge>{" "}
                  {v.actor && (
                    <span className="mono text-[12px]">{v.actor}</span>
                  )}
                </Td>
                <Td className="text-[12.5px]">
                  {v.summary}
                  {v.dnd && <Badge className="ml-2">DND</Badge>}
                </Td>
                <Td className="whitespace-nowrap text-right">
                  <Button variant="ghost" size="sm" onClick={() => setShow(v)}>
                    Compare
                  </Button>
                  {writable && v.version !== s.version && (
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => setRestore(v)}
                    >
                      <RotateCcw className="size-3.5" /> Restore
                    </Button>
                  )}
                </Td>
              </tr>
            );
          })}
        </tbody>
      </Table>
      <Dialog
        open={!!show}
        onOpenChange={(o) => !o && setShow(undefined)}
        title={`Version ${show?.version} against the current one (${s.version})`}
        wide
      >
        <div className="h-[60vh]">
          <Suspense fallback={<Spinner />}>
            {show && (
              <DiffViewer
                original={show.xml}
                modified={s.xml}
                language="xml"
                path={`simservs-${imsi}-${show.version}`}
              />
            )}
          </Suspense>
        </div>
      </Dialog>
      <Confirm
        open={!!restore}
        onOpenChange={(o) => !o && setRestore(undefined)}
        title={`Restore version ${restore?.version}?`}
        confirmLabel="Restore"
        loading={rollback.isPending}
        onConfirm={() => restore && rollback.mutate(restore.version)}
      >
        The services go back to how they were in version {restore?.version},
        recorded as a new version. The phone sees it on its next Ut read.
      </Confirm>
    </Card>
  );
}
