import { useMemo, useState } from "react";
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
  X,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { cn, fmtRelative } from "@/lib/utils";
import { ACCESSES, accessLabel } from "@/lib/access";
import {
  accessBySub,
  filterSubs,
  isFiltered,
  noFilters,
  subStats,
  type Filters,
} from "@/lib/subscriberlist";
import { AccessBadge } from "@/components/AccessBadge";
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
  Select,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { useLiveQuery } from "@/lib/live";

const pageSize = 50;
const fetchPage = 500;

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

/** Stat is one summary card; with onClick it filters the list. */
function Stat({
  label,
  value,
  hint,
  tone,
  onClick,
  active,
}: {
  label: string;
  value: number;
  hint?: string;
  tone?: "warn";
  onClick?: () => void;
  active?: boolean;
}) {
  const body = (
    <>
      <div className="label-caps">{label}</div>
      <div
        className={cn(
          "mt-1 text-xl font-semibold tabular-nums",
          tone === "warn" && value > 0 && "text-warn",
        )}
      >
        {value.toLocaleString()}
      </div>
      {hint && (
        <div className="mt-0.5 text-xs leading-snug text-fg-subtle">{hint}</div>
      )}
    </>
  );
  const cls = cn(
    "panel min-w-0 px-4 py-3 text-left",
    active && "border-accent ring-1 ring-accent/40",
  );
  return onClick ? (
    <button
      type="button"
      className={cn(cls, "cursor-pointer hover:bg-surface-2")}
      onClick={onClick}
      aria-pressed={active}
    >
      {body}
    </button>
  ) : (
    <div className={cls}>{body}</div>
  );
}

export function SubscribersPage() {
  const can = useCan();
  const navigate = useNavigate();
  const [f, setF] = useState<Filters>(noFilters);
  const [offset, setOffset] = useState(0);
  const [adding, setAdding] = useState(false);
  const [importing, setImporting] = useState(false);
  const [importingCore, setImportingCore] = useState(false);
  const { data: coreLink } = useCoreLink();
  const [backups, setBackups] = useState(false);
  const open = (imsi: string) =>
    navigate({ to: "/subscribers/$imsi", params: { imsi } });
  // Every subscriber, in pages of 500: the cards, filters and access all
  // work over the whole set, and the table pages it here.
  const { data, error, isLoading, isFetching } = useQuery({
    queryKey: ["subscribers", "all"],
    queryFn: async () => {
      const items: Schemas["Subscriber"][] = [];
      let total = 0;
      do {
        const p = await unwrap(
          api.GET("/subscribers", {
            params: { query: { q: "", limit: fetchPage, offset: items.length } },
          }),
        );
        total = p.total;
        items.push(...p.items);
        if (!p.items.length) break;
      } while (items.length < total && items.length < 20 * fetchPage);
      return { items, total };
    },
    placeholderData: keepPreviousData,
    refetchInterval: 5_000,
  });
  const canAccess = can("services.read");
  const { data: ueAccess } = useLiveQuery({
    topic: "status:ue-access",
    queryKey: ["ue-access", "all"],
    queryFn: () => unwrap(api.GET("/ims/ue-access")),
    enabled: canAccess,
    refetchInterval: 5000,
    retry: false,
  });
  // Voicemail (ADR-0033): the column shows only when mailboxes exist.
  const { data: boxes } = useQuery({
    queryKey: ["voicemail", "mailboxes"],
    queryFn: () => unwrap(api.GET("/voicemail/mailboxes")),
    refetchInterval: 5_000,
    retry: false,
  });
  const mailbox = new Map((boxes ?? []).map((b) => [b.imsi, b]));
  const vmCol = mailbox.size > 0;

  const all = data?.items ?? [];
  const accessKnown = !!ueAccess?.available;
  const access = useMemo(
    () => accessBySub(all, accessKnown ? (ueAccess?.ues ?? []) : []),
    [all, ueAccess, accessKnown],
  );
  const stats = useMemo(() => subStats(all, access, boxes ?? []), [all, access, boxes]);
  const rows = useMemo(() => filterSubs(all, f, access), [all, f, access]);
  const total = rows.length;
  const page = rows.slice(offset, offset + pageSize);
  const filtered = isFiltered(f);
  const set = (p: Partial<Filters>) => {
    setF((cur) => ({ ...cur, ...p }));
    setOffset(0);
  };
  const toggleReg = (r: Filters["reg"]) => set({ reg: f.reg === r ? "" : r });

  return (
    <Page wide>
      <PageHeader
        icon={<UserRound className="size-4.5" />}
        title="Subscribers"
        description="IMS subscribers in the HSS. Each needs the same IMSI, K and OPc in the packet core (Open5GS) and the ims APN/DNN."
        actions={
          (can("subscribers.write") || can("backup.subscribers")) && (
            <>
              {can("backup.subscribers") && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => setBackups(true)}
                >
                  <ArchiveRestore className="size-3.5" /> Backups
                </Button>
              )}
              {can("subscribers.write") && (
                <>
                  {coreLink?.linked && (
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => setImportingCore(true)}
                      title="Import every subscriber with a phone number from the linked EasyOpen5GS core: a preview first, existing subscribers are skipped."
                    >
                      <Download className="size-3.5" /> Import from core
                    </Button>
                  )}
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => setImporting(true)}
                  >
                    <Download className="size-3.5" /> Import from Open5GS
                  </Button>
                  <Button
                    variant="primary"
                    size="sm"
                    onClick={() => setAdding(true)}
                  >
                    <Plus className="size-3.5" /> Add subscriber
                  </Button>
                </>
              )}
            </>
          )
        }
      />
      <CoreImportBanner onOpen={() => setImportingCore(true)} />

      {data && (
        <div className="mb-4 grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-5">
          <Stat label="Subscribers" value={stats.total} />
          <Stat
            label="Registered Now"
            value={stats.registered}
            hint={
              accessKnown
                ? `LTE ${stats.byAccess.lte}, 5G NR ${stats.byAccess.nr}, Wi-Fi ${stats.byAccess.wifi}`
                : "Assigned an S-CSCF in the HSS"
            }
            onClick={() => toggleReg("registered")}
            active={f.reg === "registered"}
          />
          <Stat
            label="Not Registered"
            value={stats.notRegistered}
            hint="No S-CSCF assigned"
            onClick={() => toggleReg("unregistered")}
            active={f.reg === "unregistered"}
          />
          <Stat
            label="Disabled"
            value={stats.disabled}
            tone="warn"
            hint="Switched off in the HSS"
            onClick={
              stats.disabled
                ? () => set({ status: f.status === "disabled" ? "" : "disabled" })
                : undefined
            }
            active={f.status === "disabled"}
          />
          {stats.voicemail !== null && (
            <Stat
              label="With Voicemail"
              value={stats.voicemail}
              hint="Mailbox switched on"
            />
          )}
        </div>
      )}

      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div className="relative w-72 max-w-full">
          <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-fg-subtle" />
          <Input
            className="pl-8"
            placeholder="Search IMSI, MSISDN or ICCID"
            aria-label="Search"
            value={f.q}
            onChange={(e) => set({ q: e.target.value })}
          />
        </div>
        <Select
          aria-label="Registration"
          className="w-44"
          value={f.reg}
          onChange={(e) => set({ reg: e.target.value as Filters["reg"] })}
        >
          <option value="">Any registration</option>
          <option value="registered">Registered</option>
          <option value="unregistered">Not registered</option>
        </Select>
        <Select
          aria-label="Access"
          className="w-36"
          value={f.access}
          onChange={(e) => set({ access: e.target.value as Filters["access"] })}
        >
          <option value="">Any access</option>
          {ACCESSES.map((a) => (
            <option key={a} value={a}>
              {accessLabel[a]}
            </option>
          ))}
        </Select>
        <Select
          aria-label="Status"
          className="w-36"
          value={f.status}
          onChange={(e) => set({ status: e.target.value as Filters["status"] })}
        >
          <option value="">Any status</option>
          <option value="enabled">Enabled</option>
          <option value="disabled">Disabled</option>
        </Select>
        {filtered && (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              setF(noFilters);
              setOffset(0);
            }}
          >
            <X className="size-3.5" /> Clear
          </Button>
        )}
        {isFetching && <Spinner />}
        <span className="ml-auto text-[12.5px] text-fg-muted">
          {total} subscriber{total === 1 ? "" : "s"}
          {filtered ? ` of ${stats.total}` : ""}
        </span>
      </div>
      <ErrorBox error={error} className="mb-3" />
      {isLoading ? (
        <Spinner />
      ) : !page.length ? (
        <Card>
          <Empty
            icon={<UserRound className="size-5" />}
            title={filtered ? "No subscriber matches" : "No subscribers yet"}
          >
            {!filtered &&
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
                <Th title="The phone behind the SIM, read from the User-Agent of its REGISTER; dimmed with the time last seen when it is not registered">
                  Device
                </Th>
                <Th className="hidden md:table-cell">ICCID</Th>
                <Th>Status</Th>
                <Th title="Whether the HSS assigned an S-CSCF, the access the phone registered over, and how long ago">
                  Registration
                </Th>
                {vmCol && <Th>Voicemail</Th>}
              </tr>
            </thead>
            <tbody>
              {page.map((s) => (
                <tr
                  key={s.imsi}
                  className="cursor-pointer hover:bg-surface-2"
                  onClick={() => open(s.imsi)}
                >
                  <Td className="mono whitespace-nowrap">
                    <Link
                      to="/subscribers/$imsi"
                      params={{ imsi: s.imsi }}
                      className="hover:text-accent"
                      onClick={(e) => e.stopPropagation()}
                    >
                      {s.imsi}
                    </Link>
                  </Td>
                  <Td
                    className="mono max-w-40 truncate"
                    title={[s.msisdn, ...s.extra_msisdns].join(", ")}
                  >
                    {s.msisdn || <span className="text-fg-subtle">—</span>}
                    {s.extra_msisdns.length > 0 && (
                      <span className="ml-1.5 text-fg-subtle">
                        +{s.extra_msisdns.length}
                      </span>
                    )}
                  </Td>
                  <Td className="whitespace-nowrap">
                    <DeviceLabel
                      ids={[s.imsi, s.msisdn, ...s.extra_msisdns]}
                      empty="—"
                    />
                  </Td>
                  <Td className="mono hidden text-[12.5px] text-fg-muted md:table-cell">
                    {s.iccid || "—"}
                  </Td>
                  <Td className="whitespace-nowrap">
                    <div className="flex flex-wrap items-center gap-1">
                      {s.enabled ? (
                        <Badge tone="ok">enabled</Badge>
                      ) : (
                        <Badge tone="warn">disabled</Badge>
                      )}
                    </div>
                  </Td>
                  <Td className="whitespace-nowrap">
                    {s.registered ? (
                      <div
                        className="flex flex-wrap items-center gap-1.5"
                        title={[
                          s.scscf_at && `Registered ${fmtRelative(s.scscf_at)}`,
                          s.scscf && `S-CSCF ${s.scscf}`,
                          s.pcscf && `P-CSCF ${s.pcscf}`,
                        ]
                          .filter(Boolean)
                          .join("\n")}
                      >
                        <Badge tone="ok" className="cursor-default">
                          Registered
                        </Badge>
                        {(access.get(s.imsi) ?? []).map((a) => (
                          <AccessBadge key={a} access={a} linked />
                        ))}
                        {s.scscf_at && (
                          <span className="text-[12px] text-fg-subtle">
                            {fmtRelative(s.scscf_at)}
                          </span>
                        )}
                      </div>
                    ) : (
                      <Badge
                        className="cursor-default"
                        title="No S-CSCF is assigned: the phone is not registered to IMS now."
                      >
                        Not registered
                      </Badge>
                    )}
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
                aria-label="Previous page"
                disabled={offset === 0}
                onClick={() => setOffset(Math.max(0, offset - pageSize))}
              >
                <ChevronLeft className="size-4" />
              </Button>
              <Button
                size="icon"
                variant="ghost"
                aria-label="Next page"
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
