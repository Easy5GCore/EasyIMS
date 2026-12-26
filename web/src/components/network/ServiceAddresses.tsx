import { useEffect, useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import {
  ChevronRight,
  Info,
  Lock,
  Pencil,
  Plus,
  ShieldAlert,
  X,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import { useMe } from "@/lib/auth";
import { isChangeMine, markChangeMine } from "@/lib/history";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Dialog,
  ErrorBox,
  Field,
  Input,
  Segmented,
  Select,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { ReviewStep } from "@/components/config/SiteDeploy";
import { JobSteps, useJob } from "@/components/config/JobProgress";
import { ServiceDiagram } from "@/components/network/ServiceDiagram";
import { useLiveQuery } from "@/lib/live";

// Service addresses: which host address each IMS component listens on.
// The host's addresses are lanes; components are chips in the lane of the
// address they use. Drag a chip to another lane (or use its menu), save to
// the draft, then review and apply: the change is rolled back unless it is
// kept within the confirmation window, like a network change.

type BState = Schemas["BindingsState"];
type Slot = Schemas["BindingSlot"];
type Host = Schemas["BindingHost"];
type Change = Schemas["BindingChange"];
type Issue = Schemas["BindingIssue"];
type Tx = Schemas["AddressTx"];

const faceInfo: Record<
  Slot["face"],
  { label: string; tone: "info" | "accent" | "warn" | "neutral"; bar: string }
> = {
  ue: { label: "Phones (UE side)", tone: "info", bar: "border-info/40" },
  core: { label: "Packet core", tone: "accent", bar: "border-accent/40" },
  carrier: { label: "Carriers", tone: "warn", bar: "border-warn/40" },
  oam: { label: "Administration", tone: "neutral", bar: "border-line-strong" },
  internal: { label: "This host only", tone: "neutral", bar: "border-line" },
};

const isLoopback = (a: string) => a.startsWith("127.") || a === "::1";

const activeTx = (t?: Tx | null) =>
  !!t &&
  (t.status === "applying" ||
    t.status === "pending" ||
    t.status === "rolling_back");

function slotAddrs(s: Slot): string[] {
  return s.multi ? (s.addresses ?? []) : s.address ? [s.address] : [];
}

/** The slot an inheriting slot takes its address from, by name. */
const inheritLabel = (id?: string) =>
  id === "media" ? "rtpengine" : id === "pcscf" ? "the P-CSCF" : id;

/** Ports and protocol as one short string, such as 5060 udp+tcp. */
const portText = (s: Slot) =>
  [s.ports, s.proto].filter(Boolean).join(" ").trim();

export function ServiceAddresses({ writable }: { writable: boolean }) {
  const qc = useQueryClient();
  const [changes, setChanges] = useState<Record<string, Change>>({});
  const [dragging, setDragging] = useState<string | null>(null);
  const [over, setOver] = useState<string | null>(null);
  const [editing, setEditing] = useState<Slot | null>(null);
  const [reviewing, setReviewing] = useState(false);
  const [showInternal, setShowInternal] = useState(false);
  const [view, setView] = useState<"diagram" | "lanes">("diagram");

  const base = useLiveQuery({
    topic: "status:bindings",
    queryKey: ["bindings"],
    queryFn: () => unwrap(api.GET("/ims/bindings")),
    refetchInterval: 5000,
  });
  const list = Object.values(changes);
  const dirty = list.length > 0;
  const check = useQuery({
    queryKey: ["bindings-check", JSON.stringify(list)],
    queryFn: () =>
      unwrap(api.POST("/ims/bindings/check", { body: { changes: list } })),
    enabled: dirty,
    placeholderData: keepPreviousData,
  });
  const save = useMutation({
    mutationFn: () =>
      unwrap(api.PUT("/ims/bindings", { body: { changes: list } })),
    onSuccess: (st) => {
      qc.setQueryData(["bindings"], st);
      setChanges({});
      void qc.invalidateQueries({ queryKey: ["network"] });
    },
  });

  const data: BState | undefined = dirty
    ? (check.data ?? base.data)
    : base.data;

  const issuesBySlot = useMemo(() => {
    const m = new Map<string, Issue[]>();
    for (const i of data?.issues ?? [])
      m.set(i.slot, [...(m.get(i.slot) ?? []), i]);
    return m;
  }, [data]);

  if (base.isLoading) return <Spinner />;
  if (base.error || !data) return <ErrorBox error={base.error} />;

  const txBusy = activeTx(data.tx);
  const canEdit = writable && !txBusy;
  const errors = data.issues.filter((i) => i.severity === "error");
  const warnings = data.issues.filter((i) => i.severity === "warning");
  const children = (id: string) => data.slots.filter((s) => s.follows === id);
  const top = data.slots.filter((s) => !s.follows);
  const internal = top.filter(
    (s) => !s.editable && slotAddrs(s).every(isLoopback),
  );
  const placed = top.filter((s) => !internal.includes(s));
  const hostAddrs = new Set(data.hosts.map((h) => h.address));
  const lost = placed.flatMap((s) =>
    slotAddrs(s)
      .filter((a) => !hostAddrs.has(a))
      .map((a) => ({ slot: s, addr: a })),
  );
  const dns = data.slots.find((s) => s.id === "dns");

  const change = (id: string, patch: Partial<Change>) =>
    setChanges((c) => ({ ...c, [id]: { ...(c[id] ?? { id }), ...patch } }));
  const move = (s: Slot, from: string | null, to: string) => {
    if (s.multi) {
      const cur = s.addresses ?? [];
      const next = from ? cur.map((a) => (a === from ? to : a)) : [...cur, to];
      change(s.id, { addresses: [...new Set(next)] });
    } else change(s.id, { address: to });
  };
  const removeAddr = (s: Slot, a: string) =>
    change(s.id, { addresses: (s.addresses ?? []).filter((x) => x !== a) });

  const chip = (s: Slot, addr: string) => {
    const f = faceInfo[s.face];
    const own = issuesBySlot.get(s.id) ?? [];
    const kids = children(s.id);
    const movable = canEdit && s.editable;
    return (
      <div
        key={s.id + addr}
        draggable={movable}
        onDragStart={(e) => {
          e.dataTransfer.setData(
            "text/plain",
            JSON.stringify({ id: s.id, from: addr }),
          );
          e.dataTransfer.effectAllowed = "move";
          setDragging(s.id);
        }}
        onDragEnd={() => {
          setDragging(null);
          setOver(null);
        }}
        className={cn(
          "rounded-md border bg-surface px-2.5 py-2 text-[13px] shadow-sm",
          f.bar,
          movable && "cursor-grab active:cursor-grabbing",
          !s.active && "opacity-60",
          own.some((i) => i.severity === "error") && "border-err/60",
        )}
      >
        <div className="flex items-start gap-2">
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="font-semibold text-fg">{s.component}</span>
              <Badge tone={f.tone}>{f.label}</Badge>
              {!s.active && <Badge>off</Badge>}
              {s.inherited && (
                <Badge tone="neutral">follows {inheritLabel(s.inherit)}</Badge>
              )}
              {!s.editable && (
                <Lock
                  className="size-3 text-fg-subtle"
                  aria-label="Not changed here"
                />
              )}
            </div>
            <div className="text-fg-muted">{s.purpose}</div>
            <div className="mono text-[12px] text-fg-subtle">
              {portText(s)}
              {s.public && (
                <span className="ml-1 text-fg-muted">· public {s.public}</span>
              )}
            </div>
            {kids.map((k) => (
              <div
                key={k.id}
                className="mt-1 flex items-center gap-1.5 border-t border-dashed border-line pt-1 text-[12px]"
              >
                <ChevronRight className="size-3 text-fg-subtle" />
                <span className="text-fg-muted">{k.purpose}</span>
                <span className="mono text-fg-subtle">{portText(k)}</span>
                {k.face !== s.face && (
                  <Badge tone={faceInfo[k.face].tone}>
                    {faceInfo[k.face].label}
                  </Badge>
                )}
              </div>
            ))}
            {own.map((i) => (
              <p
                key={i.message}
                className={cn(
                  "mt-1 text-[12px]",
                  i.severity === "error" ? "text-err" : "text-warn",
                )}
              >
                {i.message}
              </p>
            ))}
          </div>
          <div className="flex shrink-0 items-center gap-0.5">
            {s.note && (
              <span title={s.note} className="p-1 text-fg-subtle">
                <Info className="size-3.5" aria-label={s.note} />
              </span>
            )}
            {canEdit && (s.port_editable || s.public_supported) && (
              <Button
                variant="ghost"
                size="sm"
                aria-label={`Edit ${s.component} ${s.purpose}`}
                onClick={() => setEditing(s)}
              >
                <Pencil className="size-3.5" />
              </Button>
            )}
            {canEdit && s.multi && (
              <Button
                variant="ghost"
                size="sm"
                aria-label={`Stop ${s.component} answering on ${addr}`}
                onClick={() => removeAddr(s, addr)}
              >
                <X className="size-3.5" />
              </Button>
            )}
          </div>
        </div>
        {movable && (
          <Select
            className="mt-1.5 h-7 w-full text-[12px]"
            aria-label={`Address for ${s.component} ${s.purpose}`}
            value={s.inherited ? "" : addr}
            onChange={(e) =>
              s.multi
                ? move(s, addr, e.target.value)
                : change(s.id, { address: e.target.value })
            }
          >
            {s.inherit && (
              <option value="">
                Same as {inheritLabel(s.inherit)} (
                {data.slots.find((x) => x.id === s.inherit)?.address || "—"})
              </option>
            )}
            {!hostAddrs.has(addr) && !s.inherited && (
              <option value={addr}>{addr} (not on this host)</option>
            )}
            {data.hosts.map((h) => (
              <option key={h.address} value={h.address}>
                {h.interface} · {h.address}
                {h.management ? " (management)" : ""}
                {h.up ? "" : " (down)"}
              </option>
            ))}
          </Select>
        )}
      </div>
    );
  };

  const lane = (
    key: string,
    h: Host | null,
    items: { s: Slot; a: string }[],
  ) => {
    const target = h?.address;
    return (
      <div
        key={key}
        onDragOver={(e) => {
          if (!dragging || !target) return;
          e.preventDefault();
          setOver(key);
        }}
        onDragLeave={() => setOver((o) => (o === key ? null : o))}
        onDrop={(e) => {
          e.preventDefault();
          setOver(null);
          if (!target) return;
          try {
            const d = JSON.parse(e.dataTransfer.getData("text/plain")) as {
              id: string;
              from: string;
            };
            const s = data.slots.find((x) => x.id === d.id);
            if (s && d.from !== target) move(s, d.from, target);
          } catch {
            /* not a chip */
          }
        }}
        className={cn(
          "flex min-h-32 flex-col gap-2 rounded-lg border bg-surface-2/40 p-2.5 transition-colors",
          h ? "border-line" : "border-err/50 bg-err-soft/30",
          over === key && "border-accent bg-accent-soft/40",
        )}
      >
        <div className="flex flex-wrap items-center gap-1.5 px-0.5">
          {h ? (
            <>
              <span className="mono text-[13px] font-semibold text-fg">
                {h.address}
                <span className="text-fg-subtle">/{h.prefix}</span>
              </span>
              <span className="mono text-[12px] text-fg-muted">
                {h.interface}
              </span>
              {h.management && <Badge tone="accent">management</Badge>}
              {!h.up && <Badge tone="err">down</Badge>}
            </>
          ) : (
            <span className="text-[13px] font-semibold text-err">
              Not on this host
            </span>
          )}
        </div>
        {items.map(({ s, a }) => chip(s, a))}
        {items.length === 0 && (
          <p className="px-0.5 text-[12px] text-fg-subtle">
            {dragging ? "Drop here" : "Nothing listens here."}
          </p>
        )}
        {canEdit && dns && h && !(dns.addresses ?? []).includes(h.address) && (
          <button
            type="button"
            className="mt-auto inline-flex items-center gap-1 self-start rounded px-1 text-[12px] text-fg-muted hover:text-accent"
            onClick={() => move(dns, null, h.address)}
          >
            <Plus className="size-3" /> DNS answers here
          </button>
        )}
      </div>
    );
  };

  const inLane = (addr: string) =>
    placed.flatMap((s) =>
      slotAddrs(s)
        .filter((a) => a === addr)
        .map((a) => ({ s, a })),
    );

  return (
    <Card className="mb-4">
      <CardHeader
        title="Service addresses"
        description="Which host address each IMS component listens on, and how that address is reached. Click a service in the diagram to change it (or drag it between addresses in the list view). Changes are checked as you go, saved to the draft, then applied with a confirmation window."
        actions={
          <>
            {errors.length > 0 && (
              <Badge tone="err">
                {errors.length} problem{errors.length === 1 ? "" : "s"}
              </Badge>
            )}
            {warnings.length > 0 && (
              <Badge tone="warn">
                {warnings.length} warning{warnings.length === 1 ? "" : "s"}
              </Badge>
            )}
            {check.isFetching && <Spinner />}
            {dirty && (
              <>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => setChanges({})}
                >
                  Discard
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  disabled={!writable || errors.length > 0 || check.isFetching}
                  loading={save.isPending}
                  onClick={() => save.mutate()}
                >
                  Save
                </Button>
              </>
            )}
            {!dirty && data.unapplied.length > 0 && writable && (
              <Button
                variant="primary"
                size="sm"
                disabled={txBusy}
                onClick={() => setReviewing(true)}
              >
                Review and apply
              </Button>
            )}
          </>
        }
      />
      <div className="space-y-3 p-4">
        <AddressTxDialog writable={writable} />
        {!writable && (
          <p className="text-[12.5px] text-fg-muted">
            Read-only: changing service addresses needs the config.write
            permission.
          </p>
        )}
        {!data.deployed && (
          <Callout tone="info">
            The IMS core hasn't been deployed yet. Addresses saved here are used
            by the first deployment from IMS setup.
          </Callout>
        )}
        <ErrorBox error={check.error ?? save.error} />
        {!dirty && data.unapplied.length > 0 && (
          <Callout tone="warn" title="Saved, not applied yet">
            <ul className="list-disc pl-5">
              {data.unapplied.map((u) => (
                <li key={u.slot}>
                  {u.purpose}: <span className="mono">{u.from}</span> →{" "}
                  <span className="mono">{u.to}</span>
                </li>
              ))}
            </ul>
          </Callout>
        )}
        <div className="flex flex-wrap gap-1.5 text-[12px] text-fg-muted">
          {(["ue", "core", "carrier", "oam"] as const).map((f) => (
            <Badge key={f} tone={faceInfo[f].tone}>
              {faceInfo[f].label}
            </Badge>
          ))}
          <span className="ml-1">
            Colours show who has to reach the address.
          </span>
        </div>
        <div className="flex justify-center">
          <Segmented
            value={view}
            onChange={setView}
            options={[
              { value: "diagram", label: "Diagram" },
              { value: "lanes", label: "By address" },
            ]}
          />
        </div>
        {view === "diagram" && (
          <div className="rounded-lg border border-line bg-surface p-2">
            <ServiceDiagram
              slots={data.slots}
              hosts={data.hosts}
              net={data.network}
              pending={new Set(Object.keys(changes))}
              errors={
                new Set(
                  data.issues.filter((i) => i.severity === "error").map((i) => i.slot),
                )
              }
              warnings={
                new Set(
                  data.issues.filter((i) => i.severity === "warning").map((i) => i.slot),
                )
              }
              canEdit={canEdit}
              onSelect={(id) => {
                const sl = data.slots.find((x) => x.id === id);
                if (sl) setEditing(sl);
              }}
            />
          </div>
        )}
        <div
          className={cn(
            "grid gap-3 md:grid-cols-2 2xl:grid-cols-3",
            view !== "lanes" && "hidden",
          )}
        >
          {data.hosts.map((h) =>
            lane(h.interface + h.address, h, inLane(h.address)),
          )}
          {lost.length > 0 &&
            lane(
              "lost",
              null,
              lost.map(({ slot, addr }) => ({ s: slot, a: addr })),
            )}
        </div>
        {internal.length > 0 && (
          <div className="rounded-md border border-line">
            <button
              type="button"
              className="flex w-full items-center gap-2 px-3 py-2 text-left text-[13px] text-fg-muted"
              onClick={() => setShowInternal((v) => !v)}
              aria-expanded={showInternal}
            >
              <ChevronRight
                className={cn(
                  "size-4 transition-transform",
                  showInternal && "rotate-90",
                )}
              />
              Internal:{" "}
              {internal
                .map((s) => s.component)
                .filter((v, i, a) => a.indexOf(v) === i)
                .join(", ")}{" "}
              — on loopback, no external address needed
            </button>
            {showInternal && (
              <div className="border-t border-line">
                <Table>
                  <thead>
                    <tr>
                      <Th>Component</Th>
                      <Th>Purpose</Th>
                      <Th>Address</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {internal
                      .flatMap((s) => [s, ...children(s.id)])
                      .map((s) => (
                        <tr key={s.id}>
                          <Td>{s.component}</Td>
                          <Td className="text-fg-muted">{s.purpose}</Td>
                          <Td className="mono text-[12.5px]">
                            {s.address} {portText(s)}
                          </Td>
                        </tr>
                      ))}
                  </tbody>
                </Table>
              </div>
            )}
          </div>
        )}
        <ul className="list-disc space-y-0.5 pl-5 text-[12.5px] text-fg-muted">
          <li>
            Phones learn the P-CSCF address from your packet core (the SMF or
            PGW P-CSCF address list): change it there too.
          </li>
          <li>
            Carriers must allow-list the trunk address, or its public address
            behind NAT. A trunk may share the phones&apos; interface on another
            port, or use its own interface.
          </li>
          <li>
            Applying also opens and closes the firewall rules of the moved
            services, and is rolled back unless you keep it in time.
          </li>
        </ul>
      </div>
      {editing && (
        <SlotDialog
          slot={data.slots.find((s) => s.id === editing.id) ?? editing}
          hosts={data.hosts}
          slots={data.slots}
          onClose={() => setEditing(null)}
          onSave={(patch) => {
            if (Object.keys(patch).length > 0) change(editing.id, patch);
            setEditing(null);
          }}
        />
      )}
      {reviewing && (
        <ApplyDialog
          writable={writable}
          onClose={() => setReviewing(false)}
          onApplied={() => {
            setReviewing(false);
            void qc.invalidateQueries({ queryKey: ["bindings-tx"] });
            void qc.invalidateQueries({ queryKey: ["bindings"] });
          }}
        />
      )}
    </Card>
  );
}

function SlotDialog({
  slot,
  hosts,
  slots,
  onClose,
  onSave,
}: {
  slot: Slot;
  hosts: Host[];
  slots: Slot[];
  onClose: () => void;
  onSave: (patch: Partial<Change>) => void;
}) {
  const [port, setPort] = useState(String(slot.port ?? ""));
  const [pub, setPub] = useState(slot.public ?? "");
  // A blank address makes an inheriting slot follow its parent again.
  const [addr, setAddr] = useState(slot.inherited ? "" : slot.address);
  const [addrs, setAddrs] = useState<string[]>(slot.addresses ?? []);
  const listId = `hosts-${slot.id}`;
  const parent = slots.find((x) => x.id === slot.inherit);
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={`${slot.component}: ${slot.purpose}`}
      description={slot.note}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            onClick={() => {
              const patch: Partial<Change> = {};
              if (slot.editable && slot.multi) patch.addresses = addrs;
              else if (slot.editable && addr.trim() !== (slot.inherited ? "" : slot.address))
                patch.address = addr.trim();
              const np = parseInt(port, 10) || 0;
              if (slot.port_editable && np !== (slot.port ?? 0)) patch.port = np;
              if (slot.public_supported && pub.trim() !== (slot.public ?? ""))
                patch.public = pub.trim();
              onSave(patch);
            }}
          >
            Done
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        {slot.editable && !slot.multi && (
          <Field
            label="Address"
            hint={
              slot.inherit
                ? `Leave blank to use ${inheritLabel(slot.inherit)}'s address${parent?.address ? ` (${parent.address})` : ""}. Choose one of this host's addresses or type another.`
                : "Choose one of this host's addresses or type another; it must be configured on this host before you apply."
            }
          >
            <Input
              className="mono"
              list={listId}
              value={addr}
              placeholder={parent?.address || ""}
              onChange={(e) => setAddr(e.target.value)}
            />
            <datalist id={listId}>
              {hosts.map((h) => (
                <option key={h.address} value={h.address}>
                  {h.interface}
                  {h.kind === "dummy" ? " (dummy)" : ""}
                </option>
              ))}
            </datalist>
          </Field>
        )}
        {slot.editable && slot.multi && (
          <Field label="Answers on" hint="Tick every host address that should answer. 127.0.0.1 always does.">
            <div className="max-h-48 space-y-1 overflow-auto rounded-md border border-line p-2">
              {hosts.map((h) => (
                <label key={h.address} className="flex items-center gap-2 text-[13px]">
                  <input
                    type="checkbox"
                    checked={addrs.includes(h.address)}
                    onChange={(e) =>
                      setAddrs((cur) =>
                        e.target.checked
                          ? [...cur, h.address]
                          : cur.filter((x) => x !== h.address),
                      )
                    }
                  />
                  <span className="mono">{h.address}</span>
                  <span className="text-fg-muted">{h.interface}</span>
                </label>
              ))}
            </div>
          </Field>
        )}
        {slot.port_editable && (
          <Field label="Port" hint={`Protocol: ${slot.proto}`}>
            <Input
              inputMode="numeric"
              value={port}
              onChange={(e) => setPort(e.target.value)}
            />
          </Field>
        )}
        {slot.public_supported && (
          <Field
            label={slot.public_label || "Public address"}
            hint="Only when the far end reaches this address through NAT; blank otherwise."
          >
            <Input
              className="mono"
              placeholder="none"
              value={pub}
              onChange={(e) => setPub(e.target.value)}
            />
          </Field>
        )}
        {!slot.editable && !slot.port_editable && !slot.public_supported && (
          <p className="text-[13px] text-fg-muted">
            This address is not changed here.
          </p>
        )}
      </div>
    </Dialog>
  );
}

function ApplyDialog({
  writable,
  onClose,
  onApplied,
}: {
  writable: boolean;
  onClose: () => void;
  onApplied: () => void;
}) {
  const [ack, setAck] = useState(false);
  const [timeout, setTimeout_] = useState(180);
  const review = useQuery({
    queryKey: ["bindings-review"],
    queryFn: () => unwrap(api.POST("/ims/bindings/review")),
    gcTime: 0,
  });
  const apply = useMutation({
    mutationFn: (overwrite: string[]) =>
      unwrap(
        api.POST("/ims/bindings/apply", {
          body: {
            acknowledge: ack,
            timeout_sec: timeout,
            ...(overwrite.length ? { overwrite } : {}),
          },
        }),
      ),
    onSuccess: (tx) => {
      markChangeMine(tx.id);
      onApplied();
    },
  });
  const r = review.data;
  const blocked =
    !r || r.problems.length > 0 || (r.warnings.length > 0 && !ack);
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title="Review and apply service addresses"
      description="EasyIMS deploys the saved IMS settings with the new addresses and updates the firewall, then waits for you to confirm that phones, calls and this page still work. Without confirmation it puts the previous configuration back."
      full
      footer={
        <span className="mr-auto flex items-center gap-2 text-[13px] text-fg-muted">
          Roll back unless kept within
          <Select
            className="w-24"
            value={timeout}
            onChange={(e) => setTimeout_(parseInt(e.target.value, 10))}
          >
            {[60, 120, 180, 300, 600].map((s) => (
              <option key={s} value={s}>
                {s / 60} min
              </option>
            ))}
          </Select>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
        </span>
      }
    >
      {review.isLoading && <Spinner />}
      <ErrorBox error={review.error} />
      {r && (
        <div className="space-y-4">
          {r.problems.length > 0 && (
            <Callout tone="err" title="Fix these first">
              <ul className="list-disc pl-5">
                {r.problems.map((x) => (
                  <li key={x}>{x}</li>
                ))}
              </ul>
            </Callout>
          )}
          {r.warnings.length > 0 && (
            <Callout tone="warn" title="Check before applying">
              <ul className="list-disc pl-5">
                {r.warnings.map((x) => (
                  <li key={x}>{x}</li>
                ))}
              </ul>
              <label className="mt-2 inline-flex items-center gap-2 font-medium">
                <input
                  type="checkbox"
                  checked={ack}
                  onChange={(e) => setAck(e.target.checked)}
                />{" "}
                I understand; apply anyway
              </label>
            </Callout>
          )}
          <div className="grid gap-4 lg:grid-cols-2">
            <Card>
              <CardHeader title="Addresses" />
              <Table>
                <thead>
                  <tr>
                    <Th>Service</Th>
                    <Th>Now</Th>
                    <Th>New</Th>
                  </tr>
                </thead>
                <tbody>
                  {r.changes.map((c) => (
                    <tr key={c.slot}>
                      <Td>{c.purpose}</Td>
                      <Td className="mono text-[12.5px]">{c.from}</Td>
                      <Td className="mono text-[12.5px]">{c.to}</Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            </Card>
            <Card>
              <CardHeader
                title="Firewall rules"
                description={
                  r.firewall.managed
                    ? `Mode ${r.firewall.mode}: rules follow the services.`
                    : "EasyIMS doesn't manage this host's firewall: no rule changes."
                }
              />
              {r.firewall.managed && (
                <Table>
                  <tbody>
                    {r.firewall.changes.length === 0 && (
                      <tr>
                        <Td className="text-fg-muted">No rule changes.</Td>
                      </tr>
                    )}
                    {r.firewall.changes.map((c, i) => (
                      <tr key={i}>
                        <Td className="w-16">
                          <Badge tone={c.change === "open" ? "ok" : "err"}>
                            {c.change}
                          </Badge>
                        </Td>
                        <Td>{c.service}</Td>
                        <Td className="mono text-[12.5px]">
                          {c.address} {c.proto} {c.ports}
                        </Td>
                        <Td className="text-fg-muted">from {c.from}</Td>
                      </tr>
                    ))}
                  </tbody>
                </Table>
              )}
            </Card>
          </div>
          {blocked && r.problems.length === 0 && (
            <p className="text-[12.5px] text-warn">
              Acknowledge the warnings above to apply.
            </p>
          )}
          <ReviewStep
            site={r.site}
            canDeploy={writable && !blocked}
            deploying={apply.isPending}
            onDeploy={(overwrite) => apply.mutate(overwrite)}
            error={apply.error}
            confirmTitle="Apply the new service addresses?"
            confirmLead="Writes the files above and updates the firewall."
            confirmNote={`Then you have ${timeout / 60} minutes to keep the change, or it is rolled back (which restarts the same services again).`}
          />
        </div>
      )}
    </Dialog>
  );
}

const seenKey = "easyims.addresses.seen-tx";

/**
 * AddressTxDialog follows a service-address change: its deployment, the
 * countdown to keep it, and what happened if it was rolled back. It shows
 * again on page load while a change is in progress.
 */
export function AddressTxDialog({ writable }: { writable: boolean }) {
  const qc = useQueryClient();
  const [seen, setSeen] = useState(() => localStorage.getItem(seenKey) ?? "");
  const { data } = useLiveQuery({
    topic: "status:bindings-tx",
    queryKey: ["bindings-tx"],
    queryFn: () => unwrap(api.GET("/ims/bindings/tx")),
    refetchInterval: 2000,
  });
  const tx = data?.tx;
  const me = useMe().data;
  // A change from another session can be hidden in this tab: a banner
  // stays in its place.
  const [hidden, setHidden] = useState("");
  const [now, setNow] = useState(Date.now());
  const ticking = activeTx(tx);
  useEffect(() => {
    if (!ticking) return;
    const t = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(t);
  }, [ticking]);
  const done = () => {
    void qc.invalidateQueries({ queryKey: ["bindings-tx"] });
    void qc.invalidateQueries({ queryKey: ["bindings"] });
    void qc.invalidateQueries({ queryKey: ["network"] });
  };
  const keep = useMutation({
    mutationFn: (id: string) =>
      unwrap(
        api.POST("/ims/bindings/tx/{id}/confirm", { params: { path: { id } } }),
      ),
    onSuccess: done,
  });
  const revert = useMutation({
    mutationFn: (id: string) =>
      unwrap(
        api.POST("/ims/bindings/tx/{id}/revert", { params: { path: { id } } }),
      ),
    onSuccess: done,
  });
  const job = useJob(
    tx?.status === "applying"
      ? tx.apply_job
      : tx?.status === "rolling_back" ||
          tx?.status === "rolled_back" ||
          tx?.status === "rollback_failed"
        ? tx.rollback_job
        : undefined,
  ).data;
  if (!tx) return null;
  const finished = !activeTx(tx);
  // A finished change is shown once, and only for an hour.
  const recent =
    !!tx.finished && now - new Date(tx.finished).getTime() < 3600_000;
  if (finished && (tx.status === "committed" || seen === tx.id || !recent))
    return null;
  const dismiss = () => {
    localStorage.setItem(seenKey, tx.id);
    setSeen(tx.id);
  };
  const left = tx.deadline
    ? Math.max(0, Math.round((new Date(tx.deadline).getTime() - now) / 1000))
    : 0;
  const mine = isChangeMine(tx.id);
  const who =
    (tx.actor_name || "someone") +
    (me && tx.actor_id === me.id ? " (you)" : "");
  const origin = (
    <p className="text-[12.5px] text-fg-muted">
      Started by <span className="font-medium text-fg">{who}</span>{" "}
      {mine ? "in this browser" : "from another session"} at{" "}
      {fmtTime(tx.created)} ({fmtRelative(tx.created)})
      {tx.status === "pending" && (
        <>
          {" "}
          · rolls back in{" "}
          <span className="font-semibold tabular-nums">{left}s</span>
        </>
      )}
    </p>
  );
  const title = tx.restores
    ? {
        applying: `Rolling the IMS configuration back to version #${tx.restores}…`,
        pending: "Keep the rolled-back IMS configuration?",
        rolling_back: "Putting the previous IMS configuration back…",
        rolled_back: tx.auto_reverted
          ? "The IMS configuration rollback was reverted (not confirmed in time)"
          : "The IMS configuration rollback was reverted",
        rollback_failed: "The revert did not finish",
        failed: "The IMS configuration could not be rolled back",
        committed: "",
      }[tx.status]
    : {
        applying: mine
          ? "Applying the new service addresses…"
          : "Another session is applying new service addresses…",
        pending: mine
          ? "Keep these service addresses?"
          : "A service-address change from another session is waiting for confirmation",
        rolling_back: "Rolling the service addresses back…",
        rolled_back: tx.auto_reverted
          ? "The service addresses were rolled back"
          : "The service addresses were reverted",
        rollback_failed: "The rollback did not finish",
        failed: "The service addresses could not be applied",
        committed: "",
      }[tx.status];
  const jobLink = (id?: number, label = "Job log and file diffs") =>
    id ? (
      <Link
        to="/jobs/$id"
        params={{ id: String(id) }}
        className="text-[12.5px] text-accent hover:underline"
      >
        {label}
      </Link>
    ) : null;
  // Another session's change in progress may be hidden from this tab.
  const hideable = !finished && !mine;
  if (hideable && hidden === tx.id)
    return (
      <Callout tone="warn" title={title}>
        {origin}
        <Button
          className="mt-2"
          size="sm"
          variant="outline"
          onClick={() => setHidden("")}
        >
          Show the change
        </Button>
      </Callout>
    );
  // How another session's change ended is news, not a question: a banner.
  if (finished && !mine)
    return (
      <Callout
        tone={tx.status === "rolled_back" ? "warn" : "err"}
        title={title}
      >
        {origin}
        {tx.reason && <p className="mt-1">{capitalize(tx.reason)}.</p>}
        <Button className="mt-2" size="sm" variant="outline" onClick={dismiss}>
          Dismiss
        </Button>
      </Callout>
    );
  return (
    <Dialog
      open
      onOpenChange={(o) => {
        if (o) return;
        if (finished) dismiss();
        else if (hideable) setHidden(tx.id);
      }}
      title={title}
      description={tx.summary}
      footer={
        tx.status === "pending" && writable ? (
          <>
            {!mine && (
              <Button
                variant="ghost"
                className="mr-auto"
                onClick={() => setHidden(tx.id)}
              >
                Leave it pending
              </Button>
            )}
            <Button
              variant="outline"
              disabled={revert.isPending || keep.isPending}
              onClick={() => revert.mutate(tx.id)}
            >
              {tx.restores ? "Undo the rollback" : "Roll back now"}
            </Button>
            <Button
              variant="primary"
              disabled={keep.isPending || revert.isPending || left === 0}
              onClick={() => keep.mutate(tx.id)}
            >
              {tx.restores ? "Keep the rollback" : "Keep the new addresses"}
            </Button>
          </>
        ) : finished ? (
          <Button variant="primary" onClick={dismiss}>
            Close
          </Button>
        ) : hideable ? (
          <Button variant="ghost" onClick={() => setHidden(tx.id)}>
            Hide
          </Button>
        ) : null
      }
    >
      <div className="space-y-3 text-sm">
        {origin}
        {tx.status === "pending" && (
          <div className="flex items-center gap-3">
            <ShieldAlert className="size-8 shrink-0 text-warn" />
            {mine ? (
              <p>
                The change is applied. If phones register, calls work and this
                page still works, keep it. Otherwise it is rolled back
                automatically in{" "}
                <span className="font-semibold tabular-nums">{left}s</span>.
              </p>
            ) : (
              <p>
                This change was not made in this browser: {who} applied it and
                it waits for someone to confirm it. If you don't know about it,
                leave it pending: it is rolled back automatically in{" "}
                <span className="font-semibold tabular-nums">{left}s</span>.
                Keep it only if you know that phones and calls work with the
                new addresses.
              </p>
            )}
          </div>
        )}
        {(tx.status === "rolled_back" ||
          tx.status === "failed" ||
          tx.status === "rollback_failed") && (
          <Callout
            tone={tx.status === "rolled_back" ? "warn" : "err"}
            title={tx.reason ? capitalize(tx.reason) : undefined}
          >
            {tx.status === "rolled_back" && (
              <>
                The configuration in force before the change
                {tx.rollback_to ? ` (version ${tx.rollback_to})` : ""} is back:
                files, firewall rules and services. The draft still holds the
                rejected addresses: fix them and apply again, or change them
                back.
              </>
            )}
            {tx.status === "failed" &&
              "Nothing stayed changed: the previous configuration is in force. The draft still holds the new addresses."}
            {tx.status === "rollback_failed" &&
              "Check the job log and the Services page; apply again or fix the failing service."}
          </Callout>
        )}
        {tx.changes.length > 0 && (
          <ul className="list-disc pl-5 text-[13px]">
            {tx.changes.map((c) => (
              <li key={c.slot}>
                {c.purpose}: <span className="mono">{c.from}</span> →{" "}
                <span className="mono">{c.to}</span>
              </li>
            ))}
          </ul>
        )}
        {job && !finished && <JobSteps job={job} />}
        <div className="flex gap-3">
          {jobLink(tx.apply_job, "Apply job")}
          {jobLink(tx.rollback_job, "Rollback job")}
        </div>
        {keep.error && <ErrorBox error={keep.error} />}
        {revert.error && <ErrorBox error={revert.error} />}
      </div>
    </Dialog>
  );
}

const capitalize = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
