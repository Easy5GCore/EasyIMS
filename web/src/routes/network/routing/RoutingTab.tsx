import { useEffect, useState } from "react";
import { KeyRound, Plus, Settings2, Waypoints } from "lucide-react";
import type { Schemas } from "@/lib/api";
import { presetLabel, secretTarget, summary } from "@/lib/routing";
import { Badge, Button, Callout, Card, CardHeader, Confirm, Empty, Table, Td, Th } from "@/components/ui";
import { type Model, type Routing } from "./fields";
import {
  AdvertiseDialog,
  DriftBanner,
  FRRFilesCard,
  GeneralDialog,
  ImportDialog,
  NeighborDialog,
  RotateDialog,
  TransitDialog,
} from "./dialogs";
import { AdvertisedCard, EventsCard, LearnedCard, NeighborsTable, StatusStrip, useRoutingStatus } from "./status";
import { RoutingWizard } from "./wizard";
import { CoreNodeBadge, useCoreNodes } from "@/components/packetcore/CoreNeighbors";

type State = Schemas["NetworkState"];

type Editing =
  | { kind: "transit"; index: number }
  | { kind: "neighbor"; index: number }
  | { kind: "advertise"; index: number }
  | { kind: "import" }
  | { kind: "general" }
  | { kind: "rotate"; what: { kind: "ospf"; iface: string; index: number } | { kind: "bgp"; address: string; index: number } }
  | null;

/** RoutingTab is Network → Dynamic routing (OSPF and BGP through FRR). */
export function RoutingTab({
  model,
  st,
  writable,
  canAdvanced,
  rotate,
  onRotateDone,
  onChange,
  onDraft,
  onReview,
}: {
  model: Model;
  st: State;
  writable: boolean;
  canAdvanced: boolean;
  /** A secret to rotate, from the Secrets page's link. */
  rotate?: string;
  onRotateDone: () => void;
  onChange: (fn: (m: Model) => void) => void;
  onDraft: (m: Model) => void;
  /** onReview opens the page's review; with a model, reviews that one. */
  onReview: (m?: Model) => void;
}) {
  const r = model.routing;
  const saved = st.model.routing;
  const svc = st.routing_service;
  const [wizard, setWizard] = useState(false);
  const [editing, setEditing] = useState<Editing>(null);
  const [turnOff, setTurnOff] = useState(false);
  const status = useRoutingStatus(!!saved, !!st.pending);
  const { nodes: coreNodes } = useCoreNodes();

  // The Secrets page links here with ?rotate=<secret name>.
  useEffect(() => {
    if (!rotate || !r || !writable) return;
    const t = secretTarget(r, rotate);
    if (t?.kind === "ospf") setEditing({ kind: "rotate", what: { kind: "ospf", iface: t.iface, index: t.index } });
    if (t?.kind === "bgp") setEditing({ kind: "rotate", what: { kind: "bgp", address: t.address, index: t.index } });
    onRotateDone();
  }, [rotate, r, writable, onRotateDone]);

  const edit = (fn: (r: Routing) => void) => onChange((m) => m.routing && fn(m.routing));

  if (wizard)
    return (
      <RoutingWizard
        model={model}
        st={st}
        onExit={() => setWizard(false)}
        onFinish={(nr) => {
          const m = JSON.parse(JSON.stringify(model)) as Model;
          m.routing = nr;
          onDraft(m);
          setWizard(false);
          onReview(m);
        }}
      />
    );

  if (!r)
    return (
      <div className="space-y-4">
        {svc.active && !svc.managed && (
          <Callout tone="warn" title="FRR is running with a configuration EasyIMS didn't write">
            Setting up dynamic routing here takes FRR over: its files are kept aside and put back if routing is turned off.
          </Callout>
        )}
        {saved && (
          <Callout tone="info" title="Turning dynamic routing off is in the draft">
            Review and apply to stop FRR, or discard the draft to keep it running.
          </Callout>
        )}
        <Card>
          <Empty icon={<Waypoints className="size-8" />} title="This host doesn't run a routing protocol">
            <p>
              Use OSPF or BGP to announce EasyIMS's service addresses and learn routes to the packet core. The host stays a host:
              it never forwards traffic for others, and learned routes can never take over the path to the management network.
            </p>
            {!svc.installed && (
              <p className="mt-2 text-warn">FRR is not installed. Run the EasyIMS installer again; it adds FRR stopped and disabled.</p>
            )}
            {writable && (
              <Button className="mt-4" variant="primary" disabled={!svc.installed || !!st.pending} onClick={() => setWizard(true)}>
                Set up dynamic routing
              </Button>
            )}
          </Empty>
        </Card>
      </div>
    );

  const draftOnly = !saved;
  return (
    <div className="space-y-4">
      {saved && <DriftBanner drift={st.routing_drift} writable={writable} onReapply={() => onReview(st.model)} onCapture={onDraft} />}
      {draftOnly && (
        <Callout tone="info" title="Not applied yet">
          {summary(r)} Review and apply to start FRR.
        </Callout>
      )}
      {saved && <StatusStrip s={status.data} routing={r} />}
      {saved && (
        <NeighborsTable
          s={status.data}
          error={status.error}
          writable={writable}
          onEditNeighbor={(address) => {
            const i = r.bgp?.neighbors.findIndex((n) => n.address === address) ?? -1;
            if (i >= 0) setEditing({ kind: "neighbor", index: i });
          }}
        />
      )}

      <Card>
        <CardHeader
          title="Links and neighbors"
          description={summary(r)}
          actions={
            writable && (
              <>
                <Button size="sm" variant="outline" onClick={() => setEditing({ kind: "general" })}>
                  <Settings2 className="size-3.5" /> Settings
                </Button>
                <Button size="sm" variant="outline" onClick={() => setEditing({ kind: "transit", index: -1 })}>
                  <Plus className="size-3.5" /> Transit
                </Button>
                {r.bgp && (
                  <Button size="sm" variant="primary" onClick={() => setEditing({ kind: "neighbor", index: -1 })}>
                    <Plus className="size-3.5" /> BGP neighbor
                  </Button>
                )}
              </>
            )
          }
        />
        <Table>
          <thead>
            <tr>
              <Th>Transit</Th>
              <Th>OSPF</Th>
              <Th>Authentication</Th>
              <Th>BFD</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {r.transits.map((t, i) => (
              <tr key={t.interface}>
                <Td className="mono">{t.interface}</Td>
                <Td className="text-[12.5px]">
                  {t.ospf && r.ospf ? (
                    <>
                      area <span className="mono">{t.ospf.area}</span> · {t.ospf.network}
                      {t.ospf.cost ? ` · cost ${t.ospf.cost}` : ""}
                    </>
                  ) : (
                    <span className="text-fg-muted">off (BGP only)</span>
                  )}
                </Td>
                <Td className="text-[12.5px]">
                  {t.ospf && r.ospf ? (
                    t.ospf.auth === "none" ? (
                      <Badge tone="warn">none</Badge>
                    ) : (
                      <span className="inline-flex items-center gap-1.5">
                        {t.ospf.auth} key {t.ospf.key_id}
                        {t.ospf.key ? <Badge tone="warn">new</Badge> : t.ospf.key_set ? <Badge tone="ok">stored</Badge> : <Badge tone="err">missing</Badge>}
                      </span>
                    )
                  ) : (
                    "—"
                  )}
                </Td>
                <Td className="text-[12.5px]">{t.ospf?.bfd ? "on" : "—"}</Td>
                <Td className="text-right whitespace-nowrap">
                  {writable && (
                    <>
                      {t.ospf && r.ospf && t.ospf.auth !== "none" && (
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => setEditing({ kind: "rotate", what: { kind: "ospf", iface: t.interface, index: i } })}
                        >
                          <KeyRound className="size-3.5" /> Rotate
                        </Button>
                      )}
                      <Button size="sm" variant="ghost" onClick={() => setEditing({ kind: "transit", index: i })}>
                        Edit
                      </Button>
                      <Button size="sm" variant="ghost" onClick={() => edit((x) => void x.transits.splice(i, 1))}>
                        Remove
                      </Button>
                    </>
                  )}
                </Td>
              </tr>
            ))}
            {r.transits.length === 0 && (
              <tr>
                <Td colSpan={5} className="text-fg-muted">
                  No transit link.
                </Td>
              </tr>
            )}
          </tbody>
        </Table>
        {r.bgp && (
          <Table>
            <thead>
              <tr>
                <Th>BGP neighbor (local AS {r.bgp.asn})</Th>
                <Th>Remote AS</Th>
                <Th>Password</Th>
                <Th>Limits</Th>
                <Th>BFD</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {r.bgp.neighbors.map((n, i) => (
                <tr key={n.address + i}>
                  <Td>
                    <span className="mono">{n.address}</span>
                    {coreNodes.get(n.address) && (
                      <CoreNodeBadge node={coreNodes.get(n.address)!.node} role={coreNodes.get(n.address)!.role} />
                    )}
                    {n.description && <span className="ml-2 text-[12.5px] text-fg-muted">{n.description}</span>}
                    {n.shutdown && (
                      <Badge tone="warn" className="ml-2">
                        shut down
                      </Badge>
                    )}
                    {n.import && (
                      <Badge tone="info" className="ml-2" title="This neighbor has its own import policy">
                        accepts: {presetLabel[n.import.preset]}
                      </Badge>
                    )}
                  </Td>
                  <Td className="mono">
                    {n.remote_asn}{" "}
                    <Badge tone={n.remote_asn !== r.bgp!.asn ? "info" : "warn"}>{n.remote_asn !== r.bgp!.asn ? "eBGP" : "iBGP"}</Badge>
                  </Td>
                  <Td className="text-[12.5px]">
                    {n.auth === "none" ? (
                      <span className="text-fg-muted">none</span>
                    ) : n.password ? (
                      <Badge tone="warn">new</Badge>
                    ) : n.password_set ? (
                      <Badge tone="ok">stored</Badge>
                    ) : (
                      <Badge tone="err">missing</Badge>
                    )}
                  </Td>
                  <Td className="text-[12.5px] text-fg-muted">
                    max {n.max_prefix} ({n.max_prefix_mode === "restart" ? `retry ${n.max_prefix_retry} min` : "warn"})
                    {n.hold ? ` · ${n.keepalive}/${n.hold} s` : ""}
                    {n.multihop ? ` · multihop ${n.multihop}` : ""}
                  </Td>
                  <Td className="text-[12.5px]">{n.bfd ? (n.bfd_strict ? "strict" : "on") : "—"}</Td>
                  <Td className="text-right whitespace-nowrap">
                    {writable && (
                      <>
                        {n.auth === "md5" && (
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => setEditing({ kind: "rotate", what: { kind: "bgp", address: n.address, index: i } })}
                          >
                            <KeyRound className="size-3.5" /> Rotate
                          </Button>
                        )}
                        <Button size="sm" variant="ghost" onClick={() => setEditing({ kind: "neighbor", index: i })}>
                          Edit
                        </Button>
                        <Button size="sm" variant="ghost" onClick={() => edit((x) => void x.bgp!.neighbors.splice(i, 1))}>
                          Remove
                        </Button>
                      </>
                    )}
                  </Td>
                </tr>
              ))}
              {r.bgp.neighbors.length === 0 && (
                <tr>
                  <Td colSpan={6} className="text-fg-muted">
                    No BGP neighbors.
                  </Td>
                </tr>
              )}
            </tbody>
          </Table>
        )}
      </Card>

      <div className="grid gap-4 2xl:grid-cols-2">
        <AdvertisedCard
          routing={r}
          s={status.data}
          writable={writable}
          onAdd={() => setEditing({ kind: "advertise", index: -1 })}
          onEdit={(i) => setEditing({ kind: "advertise", index: i })}
          onDelete={(i) => edit((x) => void x.advertise.splice(i, 1))}
        />
        <Card>
          <CardHeader
            title="What this host learns"
            description="The guard always rejects routes to the management network, this host's subnets and its own prefixes."
            actions={
              writable && (
                <Button size="sm" variant="outline" onClick={() => setEditing({ kind: "import" })}>
                  Edit
                </Button>
              )
            }
          />
          <dl className="grid grid-cols-[10rem_1fr] gap-x-4 gap-y-2 px-4 py-3 text-sm">
            <dt className="text-fg-muted">Accept</dt>
            <dd>
              {presetLabel[r.import.preset]}
              {r.import.preset === "custom" && <span className="mono ml-2 text-[12.5px]">{r.import.accept.join(", ")}</span>}
            </dd>
            <dt className="text-fg-muted">Never accept</dt>
            <dd>
              {!r.import.reject_ue_pools && !(r.import.reject ?? []).length ? (
                "only what the guard rejects"
              ) : (
                <>
                  {r.import.reject_ue_pools && "the UE pools"}
                  {r.import.reject_ue_pools && !!(r.import.reject ?? []).length && ", "}
                  {!!(r.import.reject ?? []).length && <span className="mono text-[12.5px]">{(r.import.reject ?? []).join(", ")}</span>}
                  <span className="text-fg-muted"> (and what the guard rejects)</span>
                </>
              )}
            </dd>
            <dt className="text-fg-muted">Default route</dt>
            <dd>{r.import.prefer_learned_default ? "a learned default wins over the static gateway" : "the static gateway stays primary"}</dd>
            <dt className="text-fg-muted">UE pools</dt>
            <dd>
              {model.routes.filter((x) => x.purpose === "ue_pool").length === 0
                ? "none configured"
                : model.routes
                    .filter((x) => x.purpose === "ue_pool")
                    .map((x) => `${x.destination}: ${x.source === "learned" ? "learned" : x.source === "learned-with-fallback" ? (x.recursive ? "learned, fallback resolved through routing" : "learned, static fallback") : "static"}`)
                    .join("; ")}
            </dd>
          </dl>
        </Card>
      </div>

      {saved && <LearnedCard />}
      {saved && <EventsCard />}
      {saved && (
        <FRRFilesCard
          advanced={r.advanced}
          canAdvanced={canAdvanced}
          writable={writable}
          onAdvanced={(v) => edit((x) => void (x.advanced = v))}
        />
      )}

      {writable && (
        <Card>
          <CardHeader
            title="Turn dynamic routing off"
            description="Stops FRR and its firewall rules in a normal change (reverted unless you keep it). Keys and passwords stay in the secret store."
            actions={
              <Button size="sm" variant="danger" onClick={() => setTurnOff(true)}>
                Turn off
              </Button>
            }
          />
        </Card>
      )}

      {editing?.kind === "transit" && (
        <TransitDialog
          model={model}
          index={editing.index}
          onClose={() => setEditing(null)}
          onSave={(t) => edit((x) => void (editing.index >= 0 ? (x.transits[editing.index] = t) : x.transits.push(t)))}
        />
      )}
      {editing?.kind === "neighbor" && r.bgp && (
        <NeighborDialog
          model={model}
          index={editing.index}
          onClose={() => setEditing(null)}
          onSave={(n) => edit((x) => void (editing.index >= 0 ? (x.bgp!.neighbors[editing.index] = n) : x.bgp!.neighbors.push(n)))}
        />
      )}
      {editing?.kind === "advertise" && (
        <AdvertiseDialog
          model={model}
          index={editing.index}
          onClose={() => setEditing(null)}
          onSave={(a) => edit((x) => void (editing.index >= 0 ? (x.advertise[editing.index] = a) : x.advertise.push(a)))}
        />
      )}
      {editing?.kind === "import" && (
        <ImportDialog model={model} guard={[]} onClose={() => setEditing(null)} onSave={(p) => edit((x) => void (x.import = p))} />
      )}
      {editing?.kind === "general" && (
        <GeneralDialog
          model={model}
          onClose={() => setEditing(null)}
          onSave={(nr) =>
            onChange((m) => {
              m.routing = nr;
              if (!nr.ospf) for (const t of nr.transits) t.ospf = undefined;
            })
          }
        />
      )}
      {editing?.kind === "rotate" && (
        <RotateDialog
          what={editing.what}
          onClose={() => setEditing(null)}
          onSave={(v) => {
            const w = editing.what;
            edit((x) => {
              if (w.kind === "ospf" && x.transits[w.index]?.ospf) x.transits[w.index].ospf!.key = v;
              if (w.kind === "bgp" && x.bgp?.neighbors[w.index]) x.bgp.neighbors[w.index].password = v;
            });
          }}
        />
      )}
      <Confirm
        open={turnOff}
        onOpenChange={setTurnOff}
        title="Turn dynamic routing off?"
        danger
        confirmLabel="Put it in the draft"
        onConfirm={() => {
          onChange((m) => {
            m.routing = undefined;
            // Learned UE pools go back to their static route to the core.
            for (const x of m.routes) if (x.source === "learned" || x.source === "learned-with-fallback") {
              x.source = undefined;
              x.recursive = undefined;
            }
          });
          setTurnOff(false);
        }}
      >
        <p>
          FRR stops, the neighbors lose this host's routes and learned routes are withdrawn. UE pools that were learned go back
          to their static route to the packet core. Nothing changes until you review and apply.
        </p>
      </Confirm>
    </div>
  );
}
