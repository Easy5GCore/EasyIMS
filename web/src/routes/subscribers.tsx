import { useState } from "react";
import {
  useMutation,
  useQuery,
  useQueryClient,
  keepPreviousData,
} from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import {
  ArchiveRestore,
  ChevronLeft,
  Download,
  ChevronRight,
  Plus,
  Search,
  UserRound,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { fmtRelative } from "@/lib/utils";
import { DeviceLabel } from "@/components/DeviceLabel";
import { Page } from "@/components/layout/AppShell";
import { ImportOpen5GS } from "@/components/subscribers/ImportOpen5GS";
import {
  CoreImportBanner,
  ImportFromCore,
} from "@/components/subscribers/ImportFromCore";
import { useCoreLink } from "@/components/packetcore/CoreLinkCard";
import { SubscriberBackups } from "@/components/subscribers/SubscriberBackups";
import {
  emptyKeys,
  KeyFields,
  keysBody,
  keysValid,
  type KeyForm,
} from "@/components/subscribers/keys";
import {
  Badge,
  Button,
  Callout,
  Card,
  Dialog,
  Empty,
  ErrorBox,
  Field,
  Input,
  PageHeader,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";

const pageSize = 50;

function MailboxCell({ b }: { b?: Schemas["Mailbox"] }) {
  if (!b) return <span className="text-fg-subtle">—</span>;
  if (!b.enabled) return <span className="text-fg-muted">off</span>;
  const waiting = b.new + b.urgent;
  return waiting > 0 ? (
    <Badge tone="accent">{waiting} new</Badge>
  ) : (
    <span className="text-fg-muted">no new</span>
  );
}

export function SubscribersPage() {
  const can = useCan();
  const navigate = useNavigate();
  const [q, setQ] = useState("");
  const [offset, setOffset] = useState(0);
  const [adding, setAdding] = useState(false);
  const [importing, setImporting] = useState(false);
  const [importingCore, setImportingCore] = useState(false);
  const { data: coreLink } = useCoreLink();
  const [backups, setBackups] = useState(false);
  const open = (imsi: string) =>
    navigate({ to: "/subscribers/$imsi", params: { imsi } });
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
  // Voicemail (ADR-0033): the column shows only when mailboxes exist.
  const { data: boxes } = useQuery({
    queryKey: ["voicemail", "mailboxes"],
    queryFn: () => unwrap(api.GET("/voicemail/mailboxes")),
    refetchInterval: 30_000,
    retry: false,
  });
  const mailbox = new Map((boxes ?? []).map((b) => [b.imsi, b]));
  const vmCol = mailbox.size > 0;

  return (
    <Page>
      <PageHeader
        icon={<UserRound className="size-4.5" />}
        title="Subscribers"
        description="IMS subscribers in the HSS. Each needs the same IMSI, K and OPc in the packet core (Open5GS) and the ims APN/DNN."
        actions={
          (can("subscribers.write") || can("backup.subscribers")) && (
            <div className="flex gap-2">
              {can("backup.subscribers") && (
                <Button variant="outline" onClick={() => setBackups(true)}>
                  <ArchiveRestore className="size-4" /> Backups
                </Button>
              )}
              {can("subscribers.write") && (
                <>
                  {coreLink?.linked && (
                    <Button
                      variant="outline"
                      onClick={() => setImportingCore(true)}
                      title="Import every subscriber with a phone number from the linked EasyOpen5GS core: a preview first, existing subscribers are skipped."
                    >
                      <Download className="size-4" /> Import from core
                    </Button>
                  )}
                  <Button variant="outline" onClick={() => setImporting(true)}>
                    <Download className="size-4" /> Import from Open5GS
                  </Button>
                  <Button onClick={() => setAdding(true)}>
                    <Plus className="size-4" /> Add subscriber
                  </Button>
                </>
              )}
            </div>
          )
        }
      />
      <CoreImportBanner onOpen={() => setImportingCore(true)} />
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
                <Th>Device</Th>
                <Th className="hidden md:table-cell">ICCID</Th>
                <Th>Status</Th>
                <Th>IMS registration</Th>
                {vmCol && <Th>Voicemail</Th>}
              </tr>
            </thead>
            <tbody>
              {data.items.map((s) => (
                <tr
                  key={s.imsi}
                  className="cursor-pointer hover:bg-surface-2"
                  onClick={() => open(s.imsi)}
                >
                  <Td className="mono">
                    <Link
                      to="/subscribers/$imsi"
                      params={{ imsi: s.imsi }}
                      className="hover:text-accent"
                      onClick={(e) => e.stopPropagation()}
                    >
                      {s.imsi}
                    </Link>
                  </Td>
                  <Td className="mono">
                    {s.msisdn}
                    {s.extra_msisdns.length > 0 && (
                      <span className="ml-1.5 text-fg-subtle">
                        +{s.extra_msisdns.length}
                      </span>
                    )}
                  </Td>
                  <Td>
                    <DeviceLabel
                      ids={[s.imsi, s.msisdn, ...s.extra_msisdns]}
                      empty="—"
                    />
                  </Td>
                  <Td className="mono hidden text-fg-muted md:table-cell">
                    {s.iccid || "—"}
                  </Td>
                  <Td>
                    <div className="flex h-5 items-center">
                      {s.enabled ? (
                        <Badge tone="ok">enabled</Badge>
                      ) : (
                        <Badge tone="warn">disabled</Badge>
                      )}
                    </div>
                  </Td>
                  <Td>
                    <div className="flex h-5 items-center">
                      {s.registered ? (
                        <span
                          className="flex items-center gap-2"
                          title={[
                            s.scscf_at &&
                              `Registered ${fmtRelative(s.scscf_at)}`,
                            s.scscf && `S-CSCF ${s.scscf}`,
                            s.pcscf && `P-CSCF ${s.pcscf}`,
                          ]
                            .filter(Boolean)
                            .join("\n")}
                        >
                          <Badge tone="ok" className="cursor-default">
                            Registered
                          </Badge>
                          {s.scscf_at && (
                            <span className="text-[12px] text-fg-subtle">
                              {fmtRelative(s.scscf_at)}
                            </span>
                          )}
                        </span>
                      ) : (
                        <Badge
                          className="cursor-default"
                          title="No S-CSCF is assigned: the phone is not registered to IMS now."
                        >
                          Not registered
                        </Badge>
                      )}
                    </div>
                  </Td>
                  {vmCol && (
                    <Td className="text-[12.5px]">
                      <MailboxCell b={mailbox.get(s.imsi)} />
                    </Td>
                  )}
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
      {importingCore && (
        <ImportFromCore onClose={() => setImportingCore(false)} />
      )}
      {backups && <SubscriberBackups onClose={() => setBackups(false)} />}
      {adding && (
        <AddSubscriber onClose={() => setAdding(false)} onCreated={open} />
      )}
    </Page>
  );
}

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
