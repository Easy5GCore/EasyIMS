import { lazy, Suspense, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { AlertTriangle, FileCode2 } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { cn, fmtRelative } from "@/lib/utils";
import { generateKey, masked, overlaps, prefix4 } from "@/lib/routing";
import { SideNav, SideNavLabel } from "@/components/layout/SidePanel";
import { Badge, Button, Callout, Card, CardHeader, Dialog, ErrorBox, Field, Input, Select, Spinner, Switch } from "@/components/ui";
import {
  type Advertised,
  type ImportPolicy,
  ImportFields,
  type Model,
  type Neighbor,
  NeighborFields,
  NumField,
  type OSPFLink,
  OSPFLinkFields,
  type Routing,
  SecretInput,
  TransitFields,
  ViaChips,
  newOSPFLink,
} from "./fields";

const CodeEditor = lazy(() => import("@/components/monaco/editors").then((m) => ({ default: m.CodeEditor })));

const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T;

function useLocal<T>(initial: T) {
  const [v, setV] = useState<T>(() => clone(initial));
  const set = (fn: (x: T) => void) =>
    setV((cur) => {
      const n = clone(cur);
      fn(n);
      return n;
    });
  return [v, set] as const;
}

function SaveFooter({ onClose, onSave, ok = true, label = "Done" }: { onClose: () => void; onSave: () => void; ok?: boolean; label?: string }) {
  return (
    <>
      <span className="mr-auto text-[12.5px] text-fg-muted">Changes join the page's draft; Review and apply commits them.</span>
      <Button variant="ghost" onClick={onClose}>
        Cancel
      </Button>
      <Button variant="primary" disabled={!ok} onClick={onSave}>
        {label}
      </Button>
    </>
  );
}

/** TransitDialog adds or edits a transit link and its OSPF settings. */
export function TransitDialog({
  model,
  index,
  onClose,
  onSave,
}: {
  model: Model;
  index: number;
  onClose: () => void;
  onSave: (t: Routing["transits"][number]) => void;
}) {
  const r = model.routing!;
  const [t, set] = useLocal<Routing["transits"][number]>(index >= 0 ? r.transits[index] : { interface: "" });
  const taken = r.transits.filter((_, i) => i !== index).map((x) => x.interface);
  const keyMissing = !!t.ospf && t.ospf.auth !== "none" && !t.ospf.key_set && !t.ospf.key;
  return (
    <Dialog
      open
      wide
      onOpenChange={(v) => !v && onClose()}
      title={index >= 0 ? `Transit ${t.interface}` : "Add a transit link"}
      description="A link to a router. OSPF runs on it when turned on here; BGP neighbors on its subnet use it too."
      footer={<SaveFooter onClose={onClose} ok={!!t.interface && !keyMissing} onSave={() => (onSave(t), onClose())} />}
    >
      <div className="space-y-5">
        <TransitFields
          iface={t.interface}
          taken={taken}
          model={model}
          onChange={(iface) =>
            set((x) => {
              // A key belongs to its interface: a renamed transit needs it again.
              if (x.interface !== iface && x.ospf) x.ospf.key_set = false;
              x.interface = iface;
            })
          }
        />
        {r.ospf ? (
          <>
            <label className="flex items-center gap-2 text-sm font-medium">
              <Switch
                checked={!!t.ospf}
                onCheckedChange={(v) => set((x) => void (x.ospf = v ? newOSPFLink() : undefined))}
                label="OSPF on this link"
              />
              OSPF on this link
            </label>
            {t.ospf && <OSPFLinkFields l={t.ospf} iface={t.interface} set={(fn) => set((x) => fn(x.ospf as OSPFLink))} />}
          </>
        ) : (
          <p className="text-[12.5px] text-fg-muted">OSPF is off (General settings): this transit is for BGP only.</p>
        )}
      </div>
    </Dialog>
  );
}

/** NeighborDialog adds or edits a BGP neighbor. */
export function NeighborDialog({
  model,
  index,
  onClose,
  onSave,
}: {
  model: Model;
  index: number;
  onClose: () => void;
  onSave: (n: Neighbor) => void;
}) {
  const bgp = model.routing!.bgp!;
  const [n, set] = useLocal<Neighbor>(
    index >= 0
      ? bgp.neighbors[index]
      : {
          address: "",
          remote_asn: 0,
          auth: "none",
          password_set: false,
          bfd: false,
          bfd_strict: false,
          keepalive: 0,
          hold: 0,
          max_prefix: 1000,
          max_prefix_mode: "restart",
          max_prefix_retry: 15,
          multihop: 0,
          shutdown: false,
        },
  );
  const dup = bgp.neighbors.some((x, i) => i !== index && x.address === n.address);
  const pwMissing = n.auth === "md5" && !n.password_set && !n.password;
  const customEmpty = !!n.import && n.import.preset === "custom" && n.import.accept.length === 0;
  const pools = [...new Set([...model.routes.filter((r) => r.purpose === "ue_pool").map((r) => r.destination), ...(model.firewall?.ue_pools ?? [])])];
  return (
    <Dialog
      open
      wide
      onOpenChange={(v) => !v && onClose()}
      title={index >= 0 ? `BGP neighbor ${bgp.neighbors[index].address}` : "Add a BGP neighbor"}
      footer={
        <SaveFooter onClose={onClose} ok={!!n.address && n.remote_asn > 0 && !dup && !pwMissing && !customEmpty} onSave={() => (onSave(n), onClose())} />
      }
    >
      {dup && <ErrorBox error="That neighbor is already configured." className="mb-3" />}
      <NeighborFields n={n} set={set} localAS={bgp.asn} interfaces={model.interfaces.map((f) => f.name)} />
      <div className="mt-5 space-y-3 border-t border-line pt-4">
        <label className="flex items-start gap-2 text-sm">
          <Switch
            checked={!!n.import}
            onCheckedChange={(v) =>
              set((x) => {
                if (v) x.import = { preset: "ue-pools", accept: [], prefer_learned_default: false };
                else delete x.import;
              })
            }
            label="Its own import policy"
          />
          <span>
            Its own import policy
            <span className="block text-[12.5px] text-fg-muted">
              Off: routes from this neighbor go through the host's import policy, like OSPF's. On: they go through the policy
              below instead, and OSPF and the other neighbors keep the host's. Use it for a packet core that announces its UE
              pools to this host alone while OSPF keeps rejecting them. The guard applies either way.
            </span>
          </span>
        </label>
        {n.import && (
          <ImportFields
            p={n.import}
            set={(fn) => set((x) => fn(x.import as ImportPolicy))}
            guard={[]}
            pools={pools}
            hasStaticDefault={false}
            neighbor
          />
        )}
      </div>
    </Dialog>
  );
}

/** AdvertiseDialog adds or edits an announced prefix. */
export function AdvertiseDialog({
  model,
  index,
  onClose,
  onSave,
}: {
  model: Model;
  index: number;
  onClose: () => void;
  onSave: (a: Advertised) => void;
}) {
  const r = model.routing!;
  const protos = [r.ospf ? "ospf" : "", r.bgp ? "bgp" : ""].filter(Boolean);
  const [a, set] = useLocal<Advertised>(
    index >= 0 ? r.advertise[index] : { prefix: "", kind: "custom", via: protos, anchor: true },
  );
  const p = prefix4(a.prefix);
  const mgmt = (model.firewall?.mgmt_sources ?? []).some((m) => p && overlaps(m, a.prefix));
  const hostBits = p && masked(a.prefix) !== a.prefix && a.prefix.includes("/");
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={index >= 0 ? `Announce ${r.advertise[index].prefix}` : "Announce a prefix"}
      description="Service addresses and interface subnets are best picked in the wizard; a custom prefix is announced as you type it."
      footer={<SaveFooter onClose={onClose} ok={!!p && a.via.length > 0 && !hostBits} onSave={() => (onSave(a), onClose())} />}
    >
      <div className="space-y-4">
        <Field label="Prefix" error={hostBits ? `Host bits are set: did you mean ${masked(a.prefix)}?` : undefined}>
          <Input className="mono" value={a.prefix} disabled={a.kind !== "custom"} onChange={(e) => set((x) => void (x.prefix = e.target.value.trim()))} />
        </Field>
        {mgmt && <Callout tone="warn">This covers the management network. Announce it only if you mean to.</Callout>}
        <Field label="Announce over">
          <ViaChips via={a.via} ospf={!!r.ospf} bgp={!!r.bgp} onChange={(v) => set((x) => void (x.via = v))} />
        </Field>
        {a.kind === "custom" && (
          <label className="flex items-start gap-2 text-sm">
            <Switch checked={a.anchor} onCheckedChange={(v) => set((x) => void (x.anchor = v))} label="Anchor" />
            <span>
              Anchor with a discard route
              <span className="block text-[12.5px] text-fg-muted">
                BGP announces a prefix only while it is in the route table; the anchor (a blackhole route for the prefix, never
                used for traffic this host has a better route for) keeps it there.
              </span>
            </span>
          </label>
        )}
        <Field label="Description">
          <Input value={a.description ?? ""} onChange={(e) => set((x) => void (x.description = e.target.value))} />
        </Field>
      </div>
    </Dialog>
  );
}

/** ImportDialog edits what the host learns. */
export function ImportDialog({
  model,
  guard,
  onClose,
  onSave,
}: {
  model: Model;
  guard: string[];
  onClose: () => void;
  onSave: (p: ImportPolicy) => void;
}) {
  const [p, set] = useLocal<ImportPolicy>(model.routing!.import);
  const pools = [...new Set([...model.routes.filter((r) => r.purpose === "ue_pool").map((r) => r.destination), ...(model.firewall?.ue_pools ?? [])])];
  return (
    <Dialog
      open
      wide
      onOpenChange={(v) => !v && onClose()}
      title="What this host learns"
      footer={<SaveFooter onClose={onClose} ok={p.preset !== "custom" || p.accept.length > 0} onSave={() => (onSave(p), onClose())} />}
    >
      <ImportFields p={p} set={set} guard={guard} pools={pools} hasStaticDefault={model.interfaces.some((f) => f.enabled && !!f.gateway4)} />
    </Dialog>
  );
}

/** GeneralDialog edits the router ID, the protocols' global settings and BFD. */
export function GeneralDialog({ model, onClose, onSave }: { model: Model; onClose: () => void; onSave: (r: Routing) => void }) {
  const [r, set] = useLocal<Routing>(model.routing!);
  const badAS = !!r.bgp && !(r.bgp.asn > 0);
  return (
    <Dialog
      open
      wide
      onOpenChange={(v) => !v && onClose()}
      title="Routing settings"
      footer={<SaveFooter onClose={onClose} ok={!badAS && (!!r.ospf || !!r.bgp)} onSave={() => (onSave(r), onClose())} />}
    >
      <div className="space-y-5">
        <Field label="Router ID" hint="An IPv4 address that names this router; empty picks one of the host's addresses (a service address first)">
          <Input className="mono" value={r.router_id} onChange={(e) => set((x) => void (x.router_id = e.target.value.trim()))} />
        </Field>
        <div className="space-y-3 rounded-md border border-line p-3">
          <label className="flex items-center gap-2 text-sm font-medium">
            <Switch
              checked={!!r.ospf}
              onCheckedChange={(v) =>
                set((x) => {
                  x.ospf = v ? { graceful_restart: false, ipv6: false } : undefined;
                  if (!v) for (const a of x.advertise) a.via = a.via.filter((p) => p !== "ospf");
                })
              }
              label="OSPF"
            />
            OSPF
          </label>
          {r.ospf && (
            <label className="flex items-center gap-2 text-sm">
              <Switch checked={r.ospf.graceful_restart} onCheckedChange={(v) => set((x) => void (x.ospf!.graceful_restart = v))} label="Graceful restart" />
              Graceful restart (neighbors keep routes while FRR restarts)
            </label>
          )}
        </div>
        <div className="space-y-3 rounded-md border border-line p-3">
          <label className="flex items-center gap-2 text-sm font-medium">
            <Switch
              checked={!!r.bgp}
              onCheckedChange={(v) =>
                set((x) => {
                  x.bgp = v ? { asn: 0, graceful_restart: "helper", neighbors: [] } : undefined;
                  if (!v) for (const a of x.advertise) a.via = a.via.filter((p) => p !== "bgp");
                })
              }
              label="BGP"
            />
            BGP
          </label>
          {r.bgp && (
            <div className="grid gap-4 sm:grid-cols-2">
              <NumField label="Local AS" hint="This host's AS number (a private one is 64512–65534 or 4200000000–4294967294)" value={r.bgp.asn} min={0} max={4294967295} onChange={(v) => set((x) => void (x.bgp!.asn = v))} />
              <Field label="Graceful restart">
                <Select value={r.bgp.graceful_restart} onChange={(e) => set((x) => void (x.bgp!.graceful_restart = e.target.value as "helper"))}>
                  <option value="helper">Helper (keep a restarting neighbor's routes)</option>
                  <option value="restart">Restart (also ask neighbors to keep ours)</option>
                  <option value="disable">Off</option>
                </Select>
              </Field>
            </div>
          )}
        </div>
        <div className="grid gap-4 sm:grid-cols-3">
          <NumField label="BFD multiplier" value={r.bfd.multiplier} min={1} max={50} onChange={(v) => set((x) => void (x.bfd.multiplier = v))} />
          <NumField label="BFD receive (ms)" value={r.bfd.rx_ms} min={10} max={60000} onChange={(v) => set((x) => void (x.bfd.rx_ms = v))} />
          <NumField label="BFD transmit (ms)" value={r.bfd.tx_ms} min={10} max={60000} onChange={(v) => set((x) => void (x.bfd.tx_ms = v))} />
        </div>
      </div>
    </Dialog>
  );
}

/** RotateDialog sets a new OSPF key or BGP password (from the Secrets
 * page's link, or a row's Rotate action). Both ends must change together:
 * the session drops until the other end has the new one. */
export function RotateDialog({
  what,
  onClose,
  onSave,
}: {
  what: { kind: "ospf"; iface: string } | { kind: "bgp"; address: string };
  onClose: () => void;
  onSave: (v: string) => void;
}) {
  const [v, setV] = useState<string | undefined>(() => (what.kind === "ospf" ? generateKey() : undefined));
  return (
    <Dialog
      open
      onOpenChange={(x) => !x && onClose()}
      title={what.kind === "ospf" ? `Rotate the OSPF key on ${what.iface}` : `Rotate the BGP password for ${what.address}`}
      description="The new value joins the page's draft; Review and apply sends it. Until the other end has the same value, the adjacency or session is down: change both within the confirmation window."
      footer={<SaveFooter onClose={onClose} ok={!!v} onSave={() => (onSave(v!), onClose())} label="Use the new value" />}
    >
      <SecretInput label={what.kind === "ospf" ? "New key" : "New password"} stored value={v} onChange={setV} hint="Generated here; copy it to the other end." />
    </Dialog>
  );
}

type Config = Schemas["NetworkRoutingConfig"];

/** FRRFilesCard shows FRR's files (masked) and the Advanced snippet. */
export function FRRFilesCard({
  advanced,
  canAdvanced,
  writable,
  onAdvanced,
}: {
  advanced: string;
  canAdvanced: boolean;
  writable: boolean;
  onAdvanced: (v: string) => void;
}) {
  const q = useQuery({
    queryKey: ["routing-config"],
    queryFn: () => unwrap(api.GET("/network/routing/config")),
    refetchInterval: 60000,
  });
  const [sel, setSel] = useState(0);
  const [editing, setEditing] = useState(false);
  const c = q.data;
  const files: { name: string; path: string; text: string; lang: string; badge?: React.ReactNode }[] = c
    ? [
        {
          name: "frr.conf",
          path: "/etc/frr/frr.conf",
          text: c.live,
          lang: "frr",
          badge: c.drift.file_changed ? <Badge tone="warn">changed outside EasyIMS</Badge> : undefined,
        },
        { name: "frr.conf as applied", path: "the copy EasyIMS kept at the last Keep", text: c.committed, lang: "frr" },
        {
          name: "running delta",
          path: "frr-reload.py --test: what FRR runs that frr.conf doesn't say",
          text: runningDelta(c),
          lang: "frr",
          badge: c.drift.running_differs ? <Badge tone="warn">differs</Badge> : undefined,
        },
        { name: "daemons", path: "/etc/frr/daemons", text: c.daemons, lang: "ini" },
        { name: "prometheus-frr-exporter", path: "/etc/default/prometheus-frr-exporter", text: c.exporter, lang: "ini" },
      ]
    : [];
  const f = files[sel];
  return (
    <Card>
      <CardHeader
        title="FRR configuration"
        description="The files EasyIMS writes, secrets masked. Lines EasyIMS has no setting for go in the Advanced snippet, appended to frr.conf and checked by FRR in the review."
        actions={
          <Button size="sm" variant={editing ? "primary" : "outline"} onClick={() => setEditing(!editing)}>
            <FileCode2 className="size-3.5" /> {editing ? "Show the files" : "Advanced snippet"}
          </Button>
        }
      />
      {q.error && <ErrorBox error={q.error} className="m-3" />}
      {editing ? (
        <div className="space-y-2 p-3">
          {!canAdvanced && (
            <Callout tone="info">Changing the Advanced snippet needs the config.advanced permission; it is shown read-only.</Callout>
          )}
          <p className="text-[12.5px] text-fg-muted">
            FRR syntax, appended after EasyIMS's lines (for example a route-map or a BGP neighbor option). It can't weaken the
            guard: the guard's route-map entry runs first. Secrets don't belong here; use the neighbor and link settings.
          </p>
          <div className="h-[340px] overflow-hidden rounded-md border border-line">
            <Suspense fallback={<Spinner />}>
              <CodeEditor value={advanced} language="frr" path="advanced.frr" readOnly={!canAdvanced || !writable} onChange={onAdvanced} />
            </Suspense>
          </div>
        </div>
      ) : (
        <div className="flex h-[420px] min-h-0">
          <SideNav id="routing-files" count={files.length} className="border-r border-line bg-surface-2/50">
            {files.map((x, i) => (
              <button
                key={x.name}
                onClick={() => setSel(i)}
                aria-current={i === sel ? "true" : undefined}
                title={x.path}
                className={cn("flex w-full items-center gap-2 border-b border-line/60 px-3 py-2 text-left", i === sel ? "bg-surface-3" : "hover:bg-surface-2")}
              >
                {x.badge ? <AlertTriangle className="size-3.5 shrink-0 text-warn" /> : <FileCode2 className="size-3.5 shrink-0 text-fg-subtle" />}
                <SideNavLabel name={x.name} title={x.path} className="mono text-[12px]" />
              </button>
            ))}
          </SideNav>
          <div className="flex min-w-0 flex-1 flex-col">
            {q.isLoading && <Spinner className="m-4" />}
            {f && (
              <>
                <div className="flex items-center gap-2 border-b border-line px-3 py-1.5 text-[12px] text-fg-muted">
                  <span className="mono truncate">{f.path}</span>
                  {f.badge}
                  {c?.drift.checked && <span className="ml-auto shrink-0">checked {fmtRelative(c.drift.checked)}</span>}
                </div>
                <div className="min-h-0 flex-1">
                  <Suspense fallback={<Spinner />}>
                    <CodeEditor value={f.text || "(empty)"} language={f.lang} path={`routing-${f.name}`} readOnly />
                  </Suspense>
                </div>
              </>
            )}
          </div>
        </div>
      )}
    </Card>
  );
}

function runningDelta(c: Config): string {
  const d = c.running_delta;
  if (!d.add.length && !d.delete.length) return "! FRR runs exactly what frr.conf says.";
  return [
    ...d.add.map((l) => `! running, not in frr.conf:\n${l.replaceAll(" > ", "\n  ")}`),
    ...d.delete.map((l) => `! in frr.conf, not running:\n${l.replaceAll(" > ", "\n  ")}`),
  ].join("\n");
}

/** DriftBanner shows FRR changed outside EasyIMS (plan §6.4): re-apply,
 * capture into Advanced, or ignore for now. Never fixed silently. */
export function DriftBanner({
  drift,
  writable,
  onReapply,
  onCapture,
}: {
  drift: Schemas["NetworkRoutingDrift"];
  writable: boolean;
  onReapply: () => void;
  onCapture: (m: Model) => void;
}) {
  const key = `easyims.routing.drift-ignored.${drift.file_changed}-${drift.running_differs}`;
  const [ignored, setIgnored] = useState(() => sessionStorage.getItem(key) === "1");
  const [result, setResult] = useState<Schemas["NetworkDriftCapture"] | null>(null);
  const capture = useMutation({
    mutationFn: () => unwrap(api.POST("/network/routing/drift/capture")),
    onSuccess: (r) => setResult(r),
  });
  if (!drift.file_changed && !drift.running_differs) return null;
  if (ignored)
    return (
      <button type="button" onClick={() => (sessionStorage.removeItem(key), setIgnored(false))} className="text-left">
        <Badge tone="warn">FRR differs from EasyIMS's settings (ignored for now: show)</Badge>
      </button>
    );
  return (
    <div className="flex flex-wrap items-start gap-3 rounded-md border border-warn/40 bg-warn-soft px-4 py-3 text-sm">
      <AlertTriangle className="mt-0.5 size-4 shrink-0 text-warn" />
      <div className="min-w-0 flex-1">
        <p className="font-medium">FRR's configuration changed outside EasyIMS</p>
        <p className="text-[13px] text-fg/90">
          {drift.file_changed && "/etc/frr/frr.conf is not what EasyIMS applied (edited, or saved with write in vtysh). "}
          {drift.running_differs && "FRR runs lines that frr.conf doesn't have, or lacks some it has (changed in vtysh and not saved). "}
          Nothing is changed until you choose. The FRR configuration card below shows the file and the running delta.
        </p>
        {capture.error && <ErrorBox error={capture.error} className="mt-2" />}
      </div>
      {writable && (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="outline" onClick={onReapply} title="A normal change: the review shows what is discarded">
            Re-apply EasyIMS's configuration
          </Button>
          <Button size="sm" variant="outline" loading={capture.isPending} onClick={() => capture.mutate()}>
            Capture into Advanced
          </Button>
        </div>
      )}
      <Button size="sm" variant="ghost" onClick={() => (sessionStorage.setItem(key, "1"), setIgnored(true))}>
        Ignore for now
      </Button>
      {result && (
        <Dialog
          open
          wide
          onOpenChange={(v) => !v && setResult(null)}
          title="Capture into Advanced"
          description="The lines FRR runs beyond EasyIMS's settings, appended to the Advanced snippet of a draft. Nothing is applied until you review it."
          footer={
            <>
              <Button variant="ghost" onClick={() => setResult(null)}>
                Cancel
              </Button>
              <Button
                variant="primary"
                disabled={!result.captured.length}
                onClick={() => {
                  onCapture(result.model);
                  setResult(null);
                }}
              >
                Use this draft
              </Button>
            </>
          }
        >
          <div className="space-y-3 text-sm">
            <p className="font-medium">Captured ({result.captured.length})</p>
            <pre className="mono max-h-48 overflow-auto rounded-md border border-line bg-surface-2 p-2 text-[12px]">
              {result.captured.join("\n") || "(nothing)"}
            </pre>
            {result.skipped.length > 0 && (
              <>
                <p className="font-medium">Not captured ({result.skipped.length})</p>
                <ul className="list-disc pl-5 text-[12.5px] text-fg-muted">
                  {result.skipped.map((s) => (
                    <li key={s} className="mono">
                      {s}
                    </li>
                  ))}
                </ul>
              </>
            )}
          </div>
        </Dialog>
      )}
    </div>
  );
}
