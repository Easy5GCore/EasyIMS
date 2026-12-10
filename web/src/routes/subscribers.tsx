import { useState } from "react";
import {
  useMutation,
  useQuery,
  useQueryClient,
  keepPreviousData,
} from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  ChevronLeft,
  Download,
  ChevronRight,
  Eye,
  EyeOff,
  KeyRound,
  Phone,
  Plus,
  Search,
  Trash2,
  UserRound,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtRelative, fmtTime } from "@/lib/utils";
import { Page } from "@/components/layout/AppShell";
import { ImportOpen5GS } from "@/components/subscribers/ImportOpen5GS";
import {
  Badge,
  Button,
  Callout,
  Card,
  Confirm,
  Dialog,
  Dot,
  Empty,
  ErrorBox,
  Field,
  Input,
  PageHeader,
  Segmented,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";

const pageSize = 50;

export function SubscribersPage() {
  const can = useCan();
  const [q, setQ] = useState("");
  const [offset, setOffset] = useState(0);
  const [adding, setAdding] = useState(false);
  const [importing, setImporting] = useState(false);
  const [open, setOpen] = useState<string>();
  const { data, error, isLoading, isFetching } = useQuery({
    queryKey: ["subscribers", q, offset],
    queryFn: () =>
      unwrap(
        api.GET("/subscribers", {
          params: { query: { q, limit: pageSize, offset } },
        }),
      ),
    placeholderData: keepPreviousData,
    refetchInterval: 15_000,
  });
  const total = data?.total ?? 0;

  return (
    <Page>
      <PageHeader
        icon={<UserRound className="size-4.5" />}
        title="Subscribers"
        description="IMS subscribers in the HSS. Each needs the same IMSI, K and OPc in the packet core (Open5GS) and the ims APN/DNN."
        actions={
          can("subscribers.write") && (
            <div className="flex gap-2">
              <Button variant="outline" onClick={() => setImporting(true)}>
                <Download className="size-4" /> Import from Open5GS
              </Button>
              <Button onClick={() => setAdding(true)}>
                <Plus className="size-4" /> Add subscriber
              </Button>
            </div>
          )
        }
      />
      <div className="mb-3 flex items-center gap-3">
        <div className="relative w-80">
          <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-fg-subtle" />
          <Input
            className="pl-8"
            placeholder="Search IMSI, MSISDN or ICCID"
            value={q}
            onChange={(e) => {
              setQ(e.target.value);
              setOffset(0);
            }}
          />
        </div>
        {isFetching && <Spinner />}
        <span className="ml-auto text-[12.5px] text-fg-muted">
          {total} subscriber{total === 1 ? "" : "s"}
        </span>
      </div>
      <ErrorBox error={error} className="mb-3" />
      {isLoading ? (
        <Spinner />
      ) : !data?.items.length ? (
        <Card>
          <Empty
            icon={<UserRound className="size-5" />}
            title={q ? "No subscriber matches" : "No subscribers yet"}
          >
            {!q &&
              can("subscribers.write") &&
              "Add the first one; deploy the IMS core first if you have not yet."}
          </Empty>
        </Card>
      ) : (
        <Card className="overflow-hidden">
          <Table>
            <thead>
              <tr>
                <Th>IMSI</Th>
                <Th>MSISDN</Th>
                <Th>Status</Th>
                <Th>IMS registration</Th>
              </tr>
            </thead>
            <tbody>
              {data.items.map((s) => (
                <tr
                  key={s.imsi}
                  className="cursor-pointer hover:bg-surface-2"
                  onClick={() => setOpen(s.imsi)}
                >
                  <Td className="mono">{s.imsi}</Td>
                  <Td className="mono">
                    {s.msisdn}
                    {s.extra_msisdns.length > 0 && (
                      <span className="ml-1.5 text-fg-subtle">
                        +{s.extra_msisdns.length}
                      </span>
                    )}
                  </Td>
                  <Td>
                    {s.enabled ? (
                      <Badge tone="ok">enabled</Badge>
                    ) : (
                      <Badge tone="warn">disabled</Badge>
                    )}
                  </Td>
                  <Td>
                    {s.registered ? (
                      <span className="inline-flex items-center gap-1.5 text-[12.5px]">
                        <Dot tone="ok" /> registered{" "}
                        {s.scscf_at && (
                          <span className="text-fg-subtle">
                            {fmtRelative(s.scscf_at)}
                          </span>
                        )}
                      </span>
                    ) : (
                      <span className="inline-flex items-center gap-1.5 text-[12.5px] text-fg-muted">
                        <Dot /> not registered
                      </span>
                    )}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
          {total > pageSize && (
            <div className="flex items-center justify-end gap-2 border-t border-line px-3 py-2 text-[12.5px] text-fg-muted">
              {offset + 1}–{Math.min(offset + pageSize, total)} of {total}
              <Button
                size="icon"
                variant="ghost"
                disabled={offset === 0}
                onClick={() => setOffset(Math.max(0, offset - pageSize))}
              >
                <ChevronLeft className="size-4" />
              </Button>
              <Button
                size="icon"
                variant="ghost"
                disabled={offset + pageSize >= total}
                onClick={() => setOffset(offset + pageSize)}
              >
                <ChevronRight className="size-4" />
              </Button>
            </div>
          )}
        </Card>
      )}
      {importing && <ImportOpen5GS onClose={() => setImporting(false)} />}
      {adding && (
        <AddSubscriber
          onClose={() => setAdding(false)}
          onCreated={(imsi) => setOpen(imsi)}
        />
      )}
      {open && (
        <SubscriberDialog imsi={open} onClose={() => setOpen(undefined)} />
      )}
    </Page>
  );
}

/* ---------- key entry ---------- */

function KeyInput({
  value,
  onChange,
  placeholder,
}: {
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
}) {
  const [show, setShow] = useState(false);
  return (
    <div className="relative">
      <Input
        className="mono pr-9 uppercase"
        type={show ? "text" : "password"}
        autoComplete="off"
        spellCheck={false}
        maxLength={32}
        placeholder={placeholder ?? "32 hex digits"}
        value={value}
        onChange={(e) => onChange(e.target.value.replace(/[^0-9a-fA-F]/g, ""))}
      />
      <button
        type="button"
        className="absolute top-1/2 right-2 -translate-y-1/2 text-fg-subtle hover:text-fg"
        onClick={() => setShow(!show)}
        title={show ? "Hide" : "Show"}
      >
        {show ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
      </button>
    </div>
  );
}

type KeyForm = {
  ki: string;
  opMode: "opc" | "op";
  secret: string;
  amf: string;
};
const emptyKeys: KeyForm = { ki: "", opMode: "opc", secret: "", amf: "8000" };
const hex32 = /^[0-9a-fA-F]{32}$/;

function KeyFields({ k, set }: { k: KeyForm; set: (k: KeyForm) => void }) {
  return (
    <div className="grid gap-4">
      <Field
        label="K (Ki)"
        error={
          k.ki && !hex32.test(k.ki) ? `${k.ki.length}/32 hex digits` : undefined
        }
      >
        <KeyInput value={k.ki} onChange={(ki) => set({ ...k, ki })} />
      </Field>
      <div className="space-y-1.5">
        <Segmented
          value={k.opMode}
          onChange={(opMode) => set({ ...k, opMode })}
          options={[
            { value: "opc", label: "OPc" },
            { value: "op", label: "OP" },
          ]}
        />
        <Field
          label={
            k.opMode === "opc" ? "OPc" : "OP (OPc is derived from K and OP)"
          }
          error={
            k.secret && !hex32.test(k.secret)
              ? `${k.secret.length}/32 hex digits`
              : undefined
          }
        >
          <KeyInput
            value={k.secret}
            onChange={(secret) => set({ ...k, secret })}
          />
        </Field>
      </div>
      <Field
        label="AMF"
        hint="Authentication management field; 8000 for most SIMs."
      >
        <Input
          className="mono w-32 uppercase"
          maxLength={4}
          value={k.amf}
          onChange={(e) =>
            set({ ...k, amf: e.target.value.replace(/[^0-9a-fA-F]/g, "") })
          }
        />
      </Field>
    </div>
  );
}

const keysValid = (k: KeyForm) =>
  hex32.test(k.ki) && hex32.test(k.secret) && /^[0-9a-fA-F]{4}$/.test(k.amf);
const keysBody = (k: KeyForm) => ({
  ki: k.ki,
  amf: k.amf,
  ...(k.opMode === "opc" ? { opc: k.secret } : { op: k.secret }),
});

/* ---------- add wizard ---------- */

function AddSubscriber({
  onClose,
  onCreated,
}: {
  onClose: () => void;
  onCreated: (imsi: string) => void;
}) {
  const qc = useQueryClient();
  const [step, setStep] = useState(0);
  const [imsi, setImsi] = useState("");
  const [msisdn, setMsisdn] = useState("");
  const [extra, setExtra] = useState("");
  const [iccid, setIccid] = useState("");
  const [keys, setKeys] = useState<KeyForm>(emptyKeys);
  const { data: site } = useQuery({
    queryKey: ["ims-site"],
    queryFn: () => unwrap(api.GET("/ims/site")),
  });
  const plmn = site ? site.effective.mcc + site.effective.mnc : "";
  const create = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/subscribers", {
          body: {
            imsi,
            msisdn: msisdn.replace(/^\+/, ""),
            extra_msisdns: extra.split(/[\s,]+/).filter(Boolean),
            iccid: iccid || undefined,
            ...keysBody(keys),
          },
        }),
      ),
    onSuccess: (s) => {
      setKeys(emptyKeys);
      void qc.invalidateQueries({ queryKey: ["subscribers"] });
      onClose();
      onCreated(s.imsi);
    },
  });
  const idValid =
    /^\d{15}$/.test(imsi) &&
    /^\+?\d{1,14}$/.test(msisdn) &&
    (!iccid || /^\d{18,20}F?$/i.test(iccid));
  const steps = ["Identity", "SIM keys", "Review"];

  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title="Add subscriber"
      description={`Step ${step + 1} of 3 · ${steps[step]}`}
      footer={
        <>
          <Button
            variant="ghost"
            onClick={() => (step === 0 ? onClose() : setStep(step - 1))}
          >
            {step === 0 ? "Cancel" : "Back"}
          </Button>
          {step < 2 ? (
            <Button
              disabled={step === 0 ? !idValid : !keysValid(keys)}
              onClick={() => setStep(step + 1)}
            >
              Next
            </Button>
          ) : (
            <Button loading={create.isPending} onClick={() => create.mutate()}>
              Add subscriber
            </Button>
          )}
        </>
      }
    >
      <ErrorBox error={create.error} className="mb-3" />
      {step === 0 && (
        <div className="grid gap-4">
          <Field
            label="IMSI"
            hint={
              plmn
                ? `15 digits, starting with this network's PLMN ${plmn}`
                : "15 digits"
            }
            error={
              imsi.length === 15 && plmn && !imsi.startsWith(plmn)
                ? `Doesn't start with ${plmn}; it won't match this network's PLMN`
                : undefined
            }
          >
            <Input
              className="mono"
              inputMode="numeric"
              maxLength={15}
              value={imsi}
              onChange={(e) => setImsi(e.target.value.replace(/\D/g, ""))}
            />
          </Field>
          <Field
            label="MSISDN"
            hint="Phone number in international format, e.g. 15551234567 (at most 14 digits)"
          >
            <Input
              className="mono"
              inputMode="tel"
              maxLength={15}
              value={msisdn}
              onChange={(e) => setMsisdn(e.target.value.replace(/[^\d+]/g, ""))}
            />
          </Field>
          <Field label="Additional MSISDNs" hint="Optional, comma-separated">
            <Input
              className="mono"
              value={extra}
              onChange={(e) => setExtra(e.target.value)}
            />
          </Field>
          <Field label="ICCID" hint="Optional; printed on the SIM">
            <Input
              className="mono"
              maxLength={20}
              value={iccid}
              onChange={(e) => setIccid(e.target.value.replace(/[^\dFf]/g, ""))}
            />
          </Field>
        </div>
      )}
      {step === 1 && (
        <div className="space-y-4">
          <Callout tone="info">
            Keys go to the HSS only. EasyIMS doesn't store or show them, and
            they never appear in logs or the audit trail.
          </Callout>
          <KeyFields k={keys} set={setKeys} />
        </div>
      )}
      {step === 2 && (
        <div className="space-y-3 text-[13px]">
          <dl className="grid grid-cols-[140px_1fr] gap-y-1.5">
            <dt className="text-fg-muted">IMSI</dt>
            <dd className="mono">{imsi}</dd>
            <dt className="text-fg-muted">MSISDN</dt>
            <dd className="mono">
              {[msisdn, ...extra.split(/[\s,]+/).filter(Boolean)].join(", ")}
            </dd>
            {iccid && (
              <>
                <dt className="text-fg-muted">ICCID</dt>
                <dd className="mono">{iccid}</dd>
              </>
            )}
            <dt className="text-fg-muted">Keys</dt>
            <dd>
              K and {keys.opMode === "opc" ? "OPc" : "OP"} entered · AMF{" "}
              {keys.amf}
            </dd>
            <dt className="text-fg-muted">IMS identities</dt>
            <dd className="mono text-[12px]">
              {imsi}@{site?.effective.domain}
              <br />
              sip:{msisdn.replace(/^\+/, "")}@{site?.effective.domain}
            </dd>
          </dl>
          <Callout tone="warn">
            Add the same subscriber (IMSI, K, OPc) with the ims APN/DNN in
            Open5GS too; EasyIMS doesn't change the packet core.
          </Callout>
        </div>
      )}
    </Dialog>
  );
}

/* ---------- details ---------- */

function SubscriberDialog({
  imsi,
  onClose,
}: {
  imsi: string;
  onClose: () => void;
}) {
  const can = useCan();
  const qc = useQueryClient();
  const writable = can("subscribers.write");
  const { data: s, error } = useQuery({
    queryKey: ["subscriber", imsi],
    queryFn: () =>
      unwrap(api.GET("/subscribers/{imsi}", { params: { path: { imsi } } })),
    refetchInterval: 10_000,
  });
  const [editing, setEditing] = useState<{ msisdn: string; extra: string }>();
  const [keys, setKeys] = useState<KeyForm>();
  const [deleting, setDeleting] = useState(false);
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["subscriber", imsi] });
    void qc.invalidateQueries({ queryKey: ["subscribers"] });
  };
  const update = useMutation({
    mutationFn: (body: Schemas["Update"]) =>
      unwrap(
        api.PATCH("/subscribers/{imsi}", { params: { path: { imsi } }, body }),
      ),
    onSuccess: () => {
      setEditing(undefined);
      refresh();
    },
  });
  const setKeysM = useMutation({
    mutationFn: (k: KeyForm) =>
      unwrap(
        api.PUT("/subscribers/{imsi}/keys", {
          params: { path: { imsi } },
          body: keysBody(k),
        }),
      ),
    onSuccess: () => setKeys(undefined),
  });
  const del = useMutation({
    mutationFn: () =>
      unwrap(api.DELETE("/subscribers/{imsi}", { params: { path: { imsi } } })),
    onSuccess: () => {
      refresh();
      onClose();
    },
  });

  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={<span className="mono">{imsi}</span>}
      description={s ? `MSISDN ${s.msisdn}` : undefined}
      wide
    >
      <ErrorBox
        error={error ?? update.error ?? setKeysM.error ?? del.error}
        className="mb-3"
      />
      {!s ? (
        <Spinner />
      ) : (
        <div className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-2">
            <Card className="p-3.5">
              <p className="mb-2 text-[12px] font-medium tracking-wide text-fg-subtle uppercase">
                Registration
              </p>
              {s.registered ? (
                <div className="space-y-1 text-[13px]">
                  <p className="flex items-center gap-1.5">
                    <Dot tone="ok" /> Registered
                  </p>
                  <p className="mono text-[12px] text-fg-muted">
                    S-CSCF {s.scscf}
                  </p>
                  {s.scscf_at && (
                    <p className="text-[12px] text-fg-subtle">
                      since {fmtTime(s.scscf_at)}
                    </p>
                  )}
                  {s.pcscf && (
                    <p className="mono text-[12px] text-fg-muted">
                      P-CSCF {s.pcscf}
                    </p>
                  )}
                </div>
              ) : (
                <p className="flex items-center gap-1.5 text-[13px] text-fg-muted">
                  <Dot /> Not registered
                </p>
              )}
            </Card>
            <Card className="p-3.5">
              <p className="mb-2 text-[12px] font-medium tracking-wide text-fg-subtle uppercase">
                Status
              </p>
              <Switch
                checked={s.enabled}
                disabled={!writable || update.isPending}
                onCheckedChange={(enabled) => update.mutate({ enabled })}
                label={
                  s.enabled ? "Enabled" : "Disabled: registration is refused"
                }
              />
              {s.iccid && (
                <p className="mono mt-2 text-[12px] text-fg-muted">
                  ICCID {s.iccid}
                </p>
              )}
              <p className="mono mt-1 text-[12px] text-fg-muted">AMF {s.amf}</p>
            </Card>
          </div>

          <Card className="p-3.5">
            <div className="mb-2 flex items-center">
              <p className="text-[12px] font-medium tracking-wide text-fg-subtle uppercase">
                Numbers
              </p>
              {writable && !editing && (
                <Button
                  size="sm"
                  variant="ghost"
                  className="ml-auto"
                  onClick={() =>
                    setEditing({
                      msisdn: s.msisdn,
                      extra: s.extra_msisdns.join(", "),
                    })
                  }
                >
                  Edit
                </Button>
              )}
            </div>
            {editing ? (
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label="MSISDN">
                  <Input
                    className="mono"
                    value={editing.msisdn}
                    onChange={(e) =>
                      setEditing({ ...editing, msisdn: e.target.value })
                    }
                  />
                </Field>
                <Field label="Additional MSISDNs">
                  <Input
                    className="mono"
                    value={editing.extra}
                    onChange={(e) =>
                      setEditing({ ...editing, extra: e.target.value })
                    }
                  />
                </Field>
                <div className="flex gap-2 sm:col-span-2">
                  <Button
                    size="sm"
                    loading={update.isPending}
                    onClick={() =>
                      update.mutate({
                        msisdn: editing.msisdn,
                        extra_msisdns: editing.extra
                          .split(/[\s,]+/)
                          .filter(Boolean),
                      })
                    }
                  >
                    Save
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => setEditing(undefined)}
                  >
                    Cancel
                  </Button>
                </div>
              </div>
            ) : (
              <div className="space-y-1 text-[13px]">
                {[s.msisdn, ...s.extra_msisdns].map((m) => (
                  <p key={m} className="mono flex items-center gap-1.5">
                    <Phone className="size-3.5 text-fg-subtle" /> {m}
                  </p>
                ))}
              </div>
            )}
          </Card>

          {writable && (
            <div className="flex flex-wrap gap-2">
              <Button
                variant="outline"
                size="sm"
                onClick={() => setKeys(emptyKeys)}
              >
                <KeyRound className="size-3.5" /> Replace SIM keys
              </Button>
              <Link to="/logs" search={{ unit: "kamailio-scscf.service" }}>
                <Button variant="ghost" size="sm">
                  S-CSCF log
                </Button>
              </Link>
              <Button
                variant="danger"
                size="sm"
                className="ml-auto"
                onClick={() => setDeleting(true)}
              >
                <Trash2 className="size-3.5" /> Delete
              </Button>
            </div>
          )}
        </div>
      )}
      {keys && (
        <Dialog
          open
          onOpenChange={(v) => !v && setKeys(undefined)}
          title="Replace SIM keys"
          description="For a SIM swap. Change them in the packet core too."
          footer={
            <>
              <Button variant="ghost" onClick={() => setKeys(undefined)}>
                Cancel
              </Button>
              <Button
                disabled={!keysValid(keys)}
                loading={setKeysM.isPending}
                onClick={() => setKeysM.mutate(keys)}
              >
                Replace keys
              </Button>
            </>
          }
        >
          <ErrorBox error={setKeysM.error} className="mb-3" />
          <KeyFields k={keys} set={setKeys} />
        </Dialog>
      )}
      <Confirm
        open={deleting}
        onOpenChange={setDeleting}
        title={`Delete ${imsi}?`}
        danger
        confirmLabel="Delete"
        loading={del.isPending}
        onConfirm={() => del.mutate()}
      >
        The subscriber is removed from the HSS and can no longer register.
        Nothing changes in the packet core.
      </Confirm>
    </Dialog>
  );
}
