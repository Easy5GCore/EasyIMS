import { useState } from "react";
import { CoreNodeBadge, useCoreNodes } from "@/components/packetcore/CoreNeighbors";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { cn, fmtRelative, fmtTime } from "@/lib/utils";
import { fmtUptime, neighborHint, ospfStuck, stateTone } from "@/lib/routing";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  Dialog,
  Dot,
  Empty,
  ErrorBox,
  Segmented,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { useLiveQuery } from "@/lib/live";

type Status = Schemas["NetworkRoutingStatus"];
type BGPNeighbor = Schemas["NetworkBGPNeighbor"];
type Routing = Schemas["NetworkRouting"];

/** The neighbor states, every few seconds (2 s while a change is pending). */
export function useRoutingStatus(on: boolean, pending: boolean) {
  return useLiveQuery({
    topic: "status:routing",
    queryKey: ["routing-status"],
    queryFn: () => unwrap(api.GET("/network/routing/status")),
    enabled: on,
    refetchInterval: pending ? 2000 : 5000,
  });
}

/** StatusStrip is the line at the top of the tab: FRR, router ID, AS,
 * areas and the neighbor counts. */
export function StatusStrip({ s, routing }: { s?: Status; routing: Routing }) {
  const svc = s?.service;
  const bgp = s?.bgp?.neighbors ?? [];
  const ospf = s?.ospf?.neighbors ?? [];
  const areas = [...new Set(routing.transits.filter((t) => t.ospf).map((t) => t.ospf!.area))];
  const up = (n: number, of: number) => (
    <span className="tabular-nums">
      <span className={cn("font-semibold", n === of && of > 0 ? "text-ok" : of > 0 ? "text-warn" : "text-fg")}>
        {n}
      </span>
      <span className="text-fg-muted"> / {of}</span>
    </span>
  );
  const item = (label: string, value: React.ReactNode) => (
    <div className="min-w-0">
      <p className="label-caps">{label}</p>
      <div className="mt-0.5 truncate text-sm text-fg">{value}</div>
    </div>
  );
  return (
    <Card className="grid grid-cols-2 gap-x-6 gap-y-3 px-4 py-3 sm:grid-cols-3 lg:grid-cols-6">
      {item(
        "FRR",
        !svc ? (
          <Spinner />
        ) : (
          <span className="inline-flex items-center gap-1.5">
            <Dot tone={svc.active ? "ok" : "err"} pulse={svc.active} />
            {svc.active ? "running" : svc.installed ? "stopped" : "not installed"}
            {svc.active && !svc.managed && <Badge tone="warn">not EasyIMS's</Badge>}
          </span>
        ),
      )}
      {item("Router ID", <span className="mono">{s?.router_id || routing.router_id || "auto"}</span>)}
      {item("BGP", routing.bgp ? <span className="mono">AS {routing.bgp.asn}</span> : <span className="text-fg-muted">off</span>)}
      {item(
        "OSPF areas",
        routing.ospf && areas.length ? <span className="mono">{areas.join(", ")}</span> : <span className="text-fg-muted">off</span>,
      )}
      {item(
        "Neighbors up",
        <span className="inline-flex gap-3">
          {routing.ospf && <span>OSPF {up(ospf.filter((n) => stateTone(n.state) === "ok").length, ospf.length)}</span>}
          {routing.bgp && <span>BGP {up(bgp.filter((n) => n.state === "Established").length, routing.bgp.neighbors.length)}</span>}
        </span>,
      )}
      {item(
        "Metrics",
        svc ? (
          <span className="inline-flex items-center gap-1.5">
            <Dot tone={svc.exporter_active ? "ok" : "neutral"} />
            {svc.exporter_active ? (
              <Link to="/dashboards" className="text-accent hover:underline">
                Routing dashboard
              </Link>
            ) : (
              "exporter off"
            )}
          </span>
        ) : (
          <Spinner />
        ),
      )}
    </Card>
  );
}

interface Row {
  key: string;
  protocol: "OSPF" | "BGP" | "BFD";
  neighbor: string;
  detail?: string;
  where: string;
  state: string;
  upMs: number;
  prefixes?: React.ReactNode;
  bfd?: string;
  hint: string;
  bgp?: BGPNeighbor;
  /** An OSPF neighbor stuck in ExStart/Exchange: where the MTU test is offered. */
  mtuTest?: { address: string; iface: string; mtu: number };
}

function rows(s: Status | undefined): Row[] {
  const out: Row[] = [];
  for (const n of s?.ospf?.neighbors ?? []) {
    const own = (s?.ospf?.interfaces ?? []).find((i) => i.name === n.interface);
    out.push({
      key: `ospf-${n.router_id}-${n.address}`,
      protocol: "OSPF",
      neighbor: n.address,
      detail: `router ${n.router_id}${n.role && n.role !== "-" ? ` · ${n.role}` : ""}`,
      where: n.interface,
      state: n.state,
      upMs: n.up_ms,
      hint: neighborHint("ospf", n.state, undefined, { iface: n.interface, mtu: own?.mtu, role: n.role }),
      mtuTest: ospfStuck(n.state) && !n.ipv6 && n.address ? { address: n.address, iface: n.interface, mtu: own?.mtu ?? 0 } : undefined,
    });
  }
  for (const n of s?.bgp?.neighbors ?? [])
    out.push({
      key: `bgp-${n.address}`,
      protocol: "BGP",
      neighbor: n.address,
      detail: n.description,
      where: `AS ${n.remote_as}`,
      state: n.state,
      upMs: n.up_ms,
      prefixes: (
        <span className="mono tabular-nums">
          {n.received} / <span className={n.accepted < n.received ? "text-warn" : ""}>{n.accepted}</span> / {n.sent}
        </span>
      ),
      bfd: n.bfd,
      // An established session's last reset is history, not a problem.
      hint: n.state === "Established" ? "" : neighborHint("bgp", n.state, n.reason || n.last_reset),
      bgp: n,
    });
  for (const p of s?.bfd ?? [])
    out.push({
      key: `bfd-${p.peer}-${p.interface}`,
      protocol: "BFD",
      neighbor: p.peer,
      detail: p.multihop ? "multihop" : undefined,
      where: p.interface || "—",
      state: p.status === "up" ? "Up" : p.status === "down" ? "Down" : p.status,
      upMs: p.uptime_s * 1000,
      hint: p.status !== "up" && p.diagnostic && p.diagnostic !== "ok" ? p.diagnostic : "",
    });
  return out;
}

/** NeighborsTable lists OSPF, BGP and BFD neighbors (plan §9.4). A BGP row
 * opens its routes. */
export function NeighborsTable({
  s,
  error,
  writable,
  onEditNeighbor,
}: {
  s?: Status;
  error: unknown;
  writable: boolean;
  onEditNeighbor: (address: string) => void;
}) {
  const [open, setOpen] = useState<BGPNeighbor | null>(null);
  const list = rows(s);
  const { nodes } = useCoreNodes();
  return (
    <Card>
      <CardHeader
        title="Neighbors"
        description="OSPF adjacencies, BGP sessions and BFD sessions, live. Prefixes are received / accepted / sent; click a BGP neighbor to see its routes."
        actions={s && <span className="text-[12px] text-fg-subtle">updated {fmtRelative(s.time)}</span>}
      />
      {error ? <ErrorBox error={error} className="m-3" /> : null}
      {(s?.errors ?? []).length > 0 && (
        <ul className="mx-4 my-2 list-disc pl-5 text-[12.5px] text-warn">
          {s!.errors.map((e) => (
            <li key={e}>{e}</li>
          ))}
        </ul>
      )}
      <Table>
        <thead>
          <tr>
            <Th>Protocol</Th>
            <Th>Neighbor</Th>
            <Th>Interface / AS</Th>
            <Th>State</Th>
            <Th>Uptime</Th>
            <Th>Prefixes</Th>
            <Th>BFD</Th>
            <Th>Last problem</Th>
          </tr>
        </thead>
        <tbody>
          {list.map((r) => (
            <tr
              key={r.key}
              className={cn(r.bgp && "cursor-pointer hover:bg-surface-2")}
              onClick={r.bgp ? () => setOpen(r.bgp!) : undefined}
              tabIndex={r.bgp ? 0 : undefined}
              onKeyDown={r.bgp ? (e) => e.key === "Enter" && setOpen(r.bgp!) : undefined}
            >
              <Td>
                <Badge tone={r.protocol === "BGP" ? "info" : r.protocol === "OSPF" ? "accent" : "neutral"}>{r.protocol}</Badge>
              </Td>
              <Td>
                <span className="mono">{r.neighbor}</span>
                {r.protocol === "BGP" && nodes.get(r.neighbor) && (
                  <CoreNodeBadge node={nodes.get(r.neighbor)!.node} role={nodes.get(r.neighbor)!.role} />
                )}
                {r.detail && <span className="ml-2 text-[12.5px] text-fg-muted">{r.detail}</span>}
              </Td>
              <Td className="mono text-[12.5px]">{r.where}</Td>
              <Td>
                <Badge tone={stateTone(r.state)}>{r.state}</Badge>
              </Td>
              <Td className="tabular-nums whitespace-nowrap">{fmtUptime(r.upMs)}</Td>
              <Td className="whitespace-nowrap">{r.prefixes ?? "—"}</Td>
              <Td className="text-[12.5px]">{r.bfd || "—"}</Td>
              <Td className="max-w-[22rem] text-[12.5px] text-fg-muted">
                {r.hint || "—"}
                {r.mtuTest && <MTUTest {...r.mtuTest} writable={writable} />}
              </Td>
            </tr>
          ))}
          {s && list.length === 0 && (
            <tr>
              <Td colSpan={8} className="text-fg-muted">
                No neighbors yet. OSPF neighbors appear once hellos match; BGP neighbors are listed as soon as they are configured.
              </Td>
            </tr>
          )}
        </tbody>
      </Table>
      {open && (
        <NeighborRoutes
          n={open}
          writable={writable}
          onClose={() => setOpen(null)}
          onEdit={() => {
            setOpen(null);
            onEditNeighbor(open.address);
          }}
        />
      )}
    </Card>
  );
}

/** MTUTest offers the don't-fragment ping to an OSPF neighbor that is stuck
 * in ExStart or Exchange: at our interface's MTU, and at 1500 (the usual
 * size on the other side). The agent runs it; it needs the network write
 * permission because it sends packets. */
function MTUTest({
  address,
  iface,
  mtu,
  writable,
}: {
  address: string;
  iface: string;
  mtu: number;
  writable: boolean;
}) {
  const run = useMutation({
    mutationFn: (size: number) =>
      unwrap(
        api.POST("/network/routing/ospf/mtu-test", {
          body: { address, interface: iface, mtu: size },
        }),
      ),
  });
  const sizes = [...new Set([mtu, 1500].filter((x) => x > 0))];
  return (
    <div className="mt-1.5 space-y-1" onClick={(e) => e.stopPropagation()}>
      <div className="flex flex-wrap items-center gap-1.5">
        {sizes.map((size) => (
          <Button
            key={size}
            size="sm"
            disabled={!writable}
            loading={run.isPending && run.variables === size}
            title={`Send three don't-fragment pings of ${size} bytes to ${address} from ${iface}`}
            onClick={() => run.mutate(size)}
          >
            Ping {address} at {size}
            {size === mtu ? " (our MTU)" : ""}
          </Button>
        ))}
      </div>
      {run.error ? <ErrorBox error={run.error} /> : null}
      {run.data && (
        <p
          className={cn(
            "text-[12px]",
            run.data.result === "ok" ? "text-ok" : run.data.result === "error" ? "text-err" : "text-warn",
          )}
        >
          {run.data.detail}
        </p>
      )}
    </div>
  );
}

type View = "advertised" | "received" | "accepted";

/** NeighborRoutes is a BGP neighbor's Advertised / Received / Accepted
 * routes, filtered ones marked with why. */
function NeighborRoutes({
  n,
  writable,
  onClose,
  onEdit,
}: {
  n: BGPNeighbor;
  writable: boolean;
  onClose: () => void;
  onEdit: () => void;
}) {
  const [view, setView] = useState<View>("received");
  const q = useQuery({
    queryKey: ["routing-bgp-routes", n.address, view],
    queryFn: () =>
      unwrap(
        api.GET("/network/routing/bgp/neighbors/{address}/routes", {
          params: { path: { address: n.address }, query: { view } },
        }),
      ),
  });
  const refresh = useMutation({
    mutationFn: (direction: "in" | "out") =>
      unwrap(
        api.POST("/network/routing/bgp/neighbors/{address}/refresh", {
          params: { path: { address: n.address } },
          body: { direction },
        }),
      ),
    onSuccess: () => void q.refetch(),
  });
  const filtered = (q.data ?? []).filter((r) => r.filtered).length;
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      wide
      title={
        <span>
          BGP neighbor <span className="mono">{n.address}</span>
          {n.description && <span className="ml-2 text-sm font-normal text-fg-muted">{n.description}</span>}
        </span>
      }
      description={`AS ${n.remote_as} · ${n.state}${n.up_ms ? ` for ${fmtUptime(n.up_ms)}` : ""} · received ${n.received}, accepted ${n.accepted}, sent ${n.sent}${n.max_prefix ? ` · max-prefix ${n.max_prefix}` : ""}`}
      footer={
        <>
          {writable && (
            <>
              <Button
                variant="ghost"
                className="mr-auto"
                loading={refresh.isPending && refresh.variables === "in"}
                onClick={() => refresh.mutate("in")}
                title="Ask the neighbor to send its routes again (route refresh); the session stays up"
              >
                <RefreshCw className="size-3.5" /> Soft refresh in
              </Button>
              <Button
                variant="ghost"
                loading={refresh.isPending && refresh.variables === "out"}
                onClick={() => refresh.mutate("out")}
                title="Send this host's routes to the neighbor again; the session stays up"
              >
                Soft refresh out
              </Button>
              <Button variant="outline" onClick={onEdit}>
                Edit neighbor
              </Button>
            </>
          )}
          <Button variant="primary" onClick={onClose}>
            Close
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-3">
          <Segmented
            value={view}
            onChange={setView}
            options={[
              { value: "advertised", label: "Advertised" },
              { value: "received", label: "Received" },
              { value: "accepted", label: "Accepted" },
            ]}
          />
          <span className="text-[12.5px] text-fg-muted">
            {view === "advertised" && "What this host sends the neighbor."}
            {view === "received" && `Everything the neighbor sent${filtered ? `; ${filtered} filtered (marked)` : ""}.`}
            {view === "accepted" && "What the import policy and the guard let in."}
          </span>
        </div>
        {refresh.error && <ErrorBox error={refresh.error} />}
        {refresh.isSuccess && <p className="text-[12.5px] text-ok">Refresh sent.</p>}
        {q.isLoading && <Spinner />}
        {q.error && <ErrorBox error={q.error} />}
        {q.data && (
          <div className="max-h-[55vh] overflow-auto rounded-md border border-line">
            <Table>
              <thead>
                <tr>
                  <Th>Prefix</Th>
                  <Th>Next hop</Th>
                  <Th>AS path</Th>
                  <Th>Origin</Th>
                  {view === "received" && <Th>Result</Th>}
                </tr>
              </thead>
              <tbody>
                {q.data.map((r) => (
                  <tr key={r.prefix + r.next_hop} className={cn(r.filtered && "bg-err-soft/40")}>
                    <Td className="mono">{r.prefix}</Td>
                    <Td className="mono text-[12.5px]">{r.next_hop || "—"}</Td>
                    <Td className="mono text-[12.5px]">{r.as_path || "(local)"}</Td>
                    <Td className="text-[12.5px]">{r.origin}</Td>
                    {view === "received" && (
                      <Td className="text-[12.5px]">
                        {r.filtered ? (
                          <span className="inline-flex items-start gap-1.5">
                            <Badge tone="err">filtered</Badge>
                            <span className="text-fg-muted">{r.filter_reason}</span>
                          </span>
                        ) : (
                          <Badge tone="ok">accepted</Badge>
                        )}
                      </Td>
                    )}
                  </tr>
                ))}
                {q.data.length === 0 && (
                  <tr>
                    <Td colSpan={5} className="text-fg-muted">
                      {view === "received" && n.state !== "Established"
                        ? "The session is not established, so nothing is received."
                        : "No routes."}
                    </Td>
                  </tr>
                )}
              </tbody>
            </Table>
          </div>
        )}
      </div>
    </Dialog>
  );
}

/** AdvertisedCard lists what this host announces and over which protocol. */
export function AdvertisedCard({
  routing,
  s,
  writable,
  onAdd,
  onEdit,
  onDelete,
}: {
  routing: Routing;
  s?: Status;
  writable: boolean;
  onAdd: () => void;
  onEdit: (i: number) => void;
  onDelete: (i: number) => void;
}) {
  const established = (s?.bgp?.neighbors ?? []).filter((n) => n.state === "Established").length;
  const full = (s?.ospf?.neighbors ?? []).filter((n) => stateTone(n.state) === "ok").length;
  return (
    <Card>
      <CardHeader
        title="Advertised networks"
        description="What this host announces. It never forwards traffic for others: only its own addresses are announced, and UE pools are learned, never advertised."
        actions={
          writable && (
            <Button size="sm" variant="primary" onClick={onAdd}>
              Add
            </Button>
          )
        }
      />
      <Table>
        <thead>
          <tr>
            <Th>Prefix</Th>
            <Th>What</Th>
            <Th>Announced over</Th>
            <Th />
          </tr>
        </thead>
        <tbody>
          {routing.advertise.map((a, i) => (
            <tr key={a.prefix}>
              <Td className="mono">{a.prefix}</Td>
              <Td className="min-w-[11rem] text-[12.5px] text-fg-muted">
                {a.kind === "service-address"
                  ? `service address on ${a.interface}`
                  : a.kind === "interface-subnet"
                    ? `subnet of ${a.interface}`
                    : `custom${a.anchor ? ", anchored" : ""}`}
                {a.description && <span className="block text-fg-subtle">{a.description}</span>}
              </Td>
              <Td className="text-[12.5px] text-fg-muted">
                {a.via.map((v) => {
                  const on = v === "bgp" ? !!routing.bgp : !!routing.ospf;
                  const n = v === "bgp" ? established : full;
                  return (
                    <span key={v} className="flex items-center gap-1.5 whitespace-nowrap py-0.5">
                      <Badge tone={v === "bgp" ? "info" : "accent"}>{v.toUpperCase()}</Badge>
                      {on ? `to ${n} neighbor${n === 1 ? "" : "s"}` : "off"}
                    </span>
                  );
                })}
              </Td>
              <Td className="w-24 text-right whitespace-nowrap">
                {writable && (
                  <>
                    <Button variant="ghost" size="sm" onClick={() => onEdit(i)}>
                      Edit
                    </Button>
                    <Button variant="ghost" size="sm" onClick={() => onDelete(i)} aria-label={`Stop announcing ${a.prefix}`}>
                      Remove
                    </Button>
                  </>
                )}
              </Td>
            </tr>
          ))}
          {routing.advertise.length === 0 && (
            <tr>
              <Td colSpan={4} className="text-fg-muted">
                Nothing is announced: the neighbors don't learn how to reach this host's services.
              </Td>
            </tr>
          )}
        </tbody>
      </Table>
    </Card>
  );
}

/** LearnedCard shows routes learned over OSPF and BGP: in use, or why not. */
export function LearnedCard() {
  const [view, setView] = useState<"rib" | "ospf">("rib");
  const [proto, setProto] = useState<"all" | "bgp" | "ospf">("all");
  const rib = useQuery({
    queryKey: ["routing-rib", proto],
    queryFn: () => unwrap(api.GET("/network/routing/rib", { params: { query: { protocol: proto } } })),
    enabled: view === "rib",
    refetchInterval: 5000,
  });
  const ospf = useLiveQuery({
    topic: "status:routing-ospf-routes",
    queryKey: ["routing-ospf-routes"],
    queryFn: () => unwrap(api.GET("/network/routing/ospf/routes")),
    enabled: view === "ospf",
    refetchInterval: 5000,
  });
  return (
    <Card>
      <CardHeader
        title="Learned routes"
        description="Routes from OSPF and BGP and whether the host uses them. A static route of EasyIMS's own wins over a learned one, unless set otherwise."
        actions={
          <div className="flex items-center gap-2">
            {view === "rib" && (
              <Segmented
                value={proto}
                onChange={setProto}
                options={[
                  { value: "all", label: "All" },
                  { value: "bgp", label: "BGP" },
                  { value: "ospf", label: "OSPF" },
                ]}
              />
            )}
            <Segmented
              value={view}
              onChange={setView}
              options={[
                { value: "rib", label: "Route table" },
                { value: "ospf", label: "OSPF database" },
              ]}
            />
          </div>
        }
      />
      {view === "rib" && (
        <>
          {rib.isLoading && <Spinner className="m-4" />}
          {rib.error && <ErrorBox error={rib.error} className="m-3" />}
          {rib.data && (
            <Table>
              <thead>
                <tr>
                  <Th>Prefix</Th>
                  <Th>From</Th>
                  <Th>Next hop</Th>
                  <Th>Distance / metric</Th>
                  <Th>Used</Th>
                </tr>
              </thead>
              <tbody>
                {rib.data.map((r, i) => (
                  <tr key={r.prefix + r.protocol + i}>
                    <Td className="mono">{r.prefix}</Td>
                    <Td>
                      <Badge tone={r.protocol === "bgp" ? "info" : r.protocol === "ospf" ? "accent" : "neutral"}>{r.protocol}</Badge>
                    </Td>
                    <Td className="mono text-[12.5px]">{r.next_hops.join(", ") || "—"}</Td>
                    <Td className="tabular-nums text-[12.5px]">
                      {r.distance} / {r.metric}
                    </Td>
                    <Td className="text-[12.5px]">
                      <span className="inline-flex items-start gap-1.5">
                        <Badge tone={r.installed ? "ok" : r.selected ? "warn" : "neutral"}>
                          {r.installed ? "in use" : "not used"}
                        </Badge>
                        {r.explanation && r.explanation !== "in use" && <span className="text-fg-muted">{r.explanation}</span>}
                      </span>
                    </Td>
                  </tr>
                ))}
                {rib.data.length === 0 && (
                  <tr>
                    <Td colSpan={5} className="text-fg-muted">
                      Nothing learned{proto !== "all" ? ` over ${proto.toUpperCase()}` : ""}.
                    </Td>
                  </tr>
                )}
              </tbody>
            </Table>
          )}
        </>
      )}
      {view === "ospf" && (
        <>
          {ospf.isLoading && <Spinner className="m-4" />}
          {ospf.error && <ErrorBox error={ospf.error} className="m-3" />}
          {ospf.data && (
            <Table>
              <thead>
                <tr>
                  <Th>Prefix</Th>
                  <Th>Type</Th>
                  <Th>Area</Th>
                  <Th>Cost</Th>
                  <Th>Next hops</Th>
                  <Th>In the route table</Th>
                </tr>
              </thead>
              <tbody>
                {ospf.data.map((r) => (
                  <tr key={r.prefix + r.type}>
                    <Td className="mono">{r.prefix}</Td>
                    <Td className="text-[12.5px]">{r.type}</Td>
                    <Td className="mono text-[12.5px]">{r.area || "—"}</Td>
                    <Td className="tabular-nums">{r.cost}</Td>
                    <Td className="mono text-[12.5px]">{r.next_hops.join(", ") || "directly attached"}</Td>
                    <Td className="text-[12.5px]">
                      <span className="inline-flex items-start gap-1.5">
                        <Badge tone={r.installed ? "ok" : "neutral"}>{r.installed ? "yes" : "no"}</Badge>
                        {r.note && <span className="text-fg-muted">{r.note}</span>}
                      </span>
                    </Td>
                  </tr>
                ))}
                {ospf.data.length === 0 && (
                  <tr>
                    <Td colSpan={6} className="text-fg-muted">
                      OSPF knows no routes.
                    </Td>
                  </tr>
                )}
              </tbody>
            </Table>
          )}
        </>
      )}
    </Card>
  );
}

/** EventsCard is the last neighbor transitions, linking to the logs. */
export function EventsCard() {
  const q = useLiveQuery({
    topic: "status:routing-events",
    queryKey: ["routing-events"],
    queryFn: () => unwrap(api.GET("/network/routing/events", { params: { query: { limit: 50 } } })),
    refetchInterval: 3000,
  });
  return (
    <Card>
      <CardHeader
        title="Events"
        description="Neighbor state changes seen since the API started (the last 50). FRR's own log lines are in Logs."
        actions={
          <Link to="/logs" search={{ fn: "routing" }} className="text-[12.5px] text-accent hover:underline">
            Routing logs
          </Link>
        }
      />
      {q.error && <ErrorBox error={q.error} className="m-3" />}
      {q.data && q.data.length === 0 && <Empty title="No neighbor changes yet" />}
      {q.data && q.data.length > 0 && (
        <Table>
          <thead>
            <tr>
              <Th>Time</Th>
              <Th>Protocol</Th>
              <Th>Neighbor</Th>
              <Th>Change</Th>
              <Th>Reason</Th>
            </tr>
          </thead>
          <tbody>
            {q.data.map((e, i) => (
              <tr key={e.time + e.neighbor + i}>
                <Td className="text-[12.5px] whitespace-nowrap" title={fmtTime(e.time)}>
                  {fmtRelative(e.time)}
                </Td>
                <Td>
                  <Badge>{e.protocol.toUpperCase()}</Badge>
                </Td>
                <Td className="mono text-[12.5px]">{e.neighbor}</Td>
                <Td className="text-[12.5px]">
                  <Badge tone={stateTone(e.from)}>{e.from || "—"}</Badge> → <Badge tone={stateTone(e.to)}>{e.to}</Badge>
                </Td>
                <Td className="text-[12.5px] text-fg-muted">{e.reason || "—"}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
    </Card>
  );
}
