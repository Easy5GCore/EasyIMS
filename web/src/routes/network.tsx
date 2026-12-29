import { SectionLayout } from "@/components/layout/SectionLayout";
import { pageSections } from "@/lib/sectionpages";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link as RouterLink, useNavigate, useSearch } from "@tanstack/react-router";
import {
  ArrowDown,
  ArrowUp,
  History,
  MoreHorizontal,
  Network,
  Plus,
  ShieldAlert,
  Trash2,
} from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { takeStagedNetwork } from "@/lib/networkstage";
import { cn, fmtBytes, fmtRelative, fmtTime } from "@/lib/utils";
import { isChangeMine, markChangeMine } from "@/lib/history";
import { Page } from "@/components/layout/AppShell";
import {
  AddressTxDialog,
  ServiceAddresses,
} from "@/components/network/ServiceAddresses";
import {
  networkSearch,
  networkTab,
  type NetworkTab,
} from "@/lib/networktabs";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Dialog,
  Dot,
  Empty,
  ErrorBox,
  Field,
  Input,
  Menu,
  MenuItem,
  PageActionBar,
  PageHeader,
  Segmented,
  Select,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
  Textarea,
} from "@/components/ui";
import {
  HistoryButton,
  useNetworkTxFollowed,
} from "@/components/history/SettingsHistory";
import { RoutingTab } from "@/routes/network/routing/RoutingTab";
import { useRoutingStatus } from "@/routes/network/routing/status";
import { fmtUptime, stateTone as routingTone, summary as routingSummary, transitBadge } from "@/lib/routing";
import { listText, parseList } from "@/lib/listfield";
import { useLiveQuery } from "@/lib/live";

const DiffViewer = lazy(() =>
  import("@/components/monaco/editors").then((m) => ({
    default: m.DiffViewer,
  })),
);

type Model = Schemas["NetworkModel"];
type Iface = Schemas["NetworkInterface"];
type NRoute = Schemas["NetworkRoute"];
type Link = Schemas["NetLink"];
type State = Schemas["NetworkState"];
type Tx = Schemas["NetworkTx"];
type Preview = Schemas["NetworkPreview"];
type Kind = Iface["kind"];

const kindLabel: Record<Kind, string> = {
  ethernet: "Ethernet",
  dummy: "Dummy",
  vlan: "VLAN",
  bridge: "Bridge",
  bond: "Bond",
};

const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T;

function blank(kind: Kind): Iface {
  return {
    name: "",
    kind,
    enabled: true,
    dhcp4: false,
    dhcp6: false,
    accept_ra: kind === "ethernet",
    addresses: [],
    ...(kind === "bond"
      ? { bond: { mode: "active-backup", mii_monitor_ms: 100 }, members: [] }
      : {}),
    ...(kind === "bridge" ? { bridge: { stp: false }, members: [] } : {}),
  };
}

/** Per-link receive/transmit rates from successive samples. */
function useRates(links: Link[] | undefined) {
  const prev = useRef(new Map<string, { t: number; rx: number; tx: number }>());
  const [rates, setRates] = useState<
    Record<string, { rx: number; tx: number }>
  >({});
  useEffect(() => {
    if (!links) return;
    const now = Date.now();
    const next: Record<string, { rx: number; tx: number }> = {};
    for (const l of links) {
      const p = prev.current.get(l.name);
      if (p && now > p.t) {
        const dt = (now - p.t) / 1000;
        next[l.name] = {
          rx: Math.max(0, (l.stats.rx_bytes - p.rx) / dt),
          tx: Math.max(0, (l.stats.tx_bytes - p.tx) / dt),
        };
      }
      prev.current.set(l.name, {
        t: now,
        rx: l.stats.rx_bytes,
        tx: l.stats.tx_bytes,
      });
    }
    if (Object.keys(next).length) setRates(next);
  }, [links]);
  return rates;
}

const rate = (b?: number) => (b === undefined ? "—" : `${fmtBytes(b)}/s`);

export function NetworkPage() {
  const can = useCan();
  const writable = can("network.write");
  const configWritable = can("config.write");
  const {
    data: st,
    error,
    isLoading,
  } = useLiveQuery({
    topic: "status:network",
    queryKey: ["network"],
    queryFn: () => unwrap(api.GET("/network")),
    refetchInterval: 3000,
  });
  const [draft, setDraft] = useState<Model | null>(null);
  // The open tab is in the address (/network?tab=bindings), so other pages
  // and the docs can link to it.
  const search = useSearch({ strict: false }) as { tab?: string; rotate?: string };
  const items = pageSections<NetworkTab>("/network");
  const tab = networkTab(search.tab);
  const navigate = useNavigate();
  // Moving to a section drops a pending routing-secret rotation (networkSearch).
  const setTab = (t: NetworkTab) =>
    void navigate({ to: "/network", search: networkSearch(t) });
  const clearRotate = useCallback(
    () => void navigate({ to: "/network", search: networkSearch("routing"), replace: true }),
    [navigate],
  );
  // Service bindings are IMS configuration (config.write), saved and
  // applied on their own: the host network draft's actions don't apply.
  const bindings = tab === "bindings";
  const [editing, setEditing] = useState<{
    iface: Iface;
    isNew: boolean;
  } | null>(null);
  const [routeEdit, setRouteEdit] = useState<{
    route: NRoute;
    index: number;
    pool?: boolean;
  } | null>(null);
  // The model under review: the draft, or (re-applying after FRR drifted)
  // the saved one.
  const [reviewing, setReviewing] = useState<Model | null>(null);
  const rates = useRates(st?.links);
  // A rollback started from the History dialog is confirmed there.
  const followed = useNetworkTxFollowed(st?.pending?.id);
  const qc = useQueryClient();
  const dismissRestored = useMutation({
    mutationFn: () => unwrap(api.DELETE("/network/restored")),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["network"] }),
  });

  // A model staged by the IMS setup wizard (its addressing plan's host
  // changes) becomes the draft and opens the usual review: nothing is
  // applied before it is validated and confirmed here.
  const loaded = !!st;
  useEffect(() => {
    if (!loaded || !writable) return;
    const staged = takeStagedNetwork<Model>();
    if (staged) {
      setDraft(staged);
      setReviewing(staged);
    }
  }, [loaded, writable]);

  const model = draft ?? st?.model;
  const dirty =
    !!draft && !!st && JSON.stringify(draft) !== JSON.stringify(st.model);
  const change = (fn: (m: Model) => void) => {
    if (!st) return;
    const m = clone(draft ?? st.model);
    fn(m);
    setDraft(m);
  };

  if (isLoading) return <Spinner />;
  if (error || !st || !model) return <ErrorBox error={error} />;

  const live = new Map(st.links.map((l) => [l.name, l]));
  const unmanaged = st.links.filter(
    (l) =>
      l.kind === "device" &&
      l.name !== "lo" &&
      !model.interfaces.some((i) => i.name === l.name) &&
      !/^(docker|veth|virbr|br-)/.test(l.name),
  );
  const usedBy = (addr: string) =>
    st.bindings
      .filter((b) => b.address === addr.split("/")[0])
      .map((b) => b.used_by);

  return (
    <SectionLayout id="network" title="Network" sections={items} current={tab} onSelect={setTab}>
    <Page wide>
      <PageHeader
        title="Network"
        icon={<Network className="size-5" />}
        description="Interfaces, addresses, routes and DNS for this host. Every change is checked, applied, and reverted automatically unless you confirm it still works."
        actions={
          <div className="flex items-center gap-2">
            {bindings ? (
              <HistoryButton kind="site" label="IMS configuration history" />
            ) : (
              <HistoryButton kind="network" />
            )}
            {writable && tab === "interfaces" && (
              <Menu
                trigger={
                  <Button variant="primary">
                    <Plus className="size-4" /> Add interface
                  </Button>
                }
              >
                {(["dummy", "vlan", "bridge", "bond"] as Kind[]).map((k) => (
                  <MenuItem
                    key={k}
                    onSelect={() =>
                      setEditing({ iface: blank(k), isNew: true })
                    }
                  >
                    {kindLabel[k]}
                    <span className="ml-2 text-xs text-fg-subtle">
                      {
                        {
                          dummy: "addresses for services to bind to",
                          vlan: "tagged sub-interface",
                          bridge: "layer-2 switch",
                          bond: "link aggregation",
                          ethernet: "",
                        }[k]
                      }
                    </span>
                  </MenuItem>
                ))}
              </Menu>
            )}
          </div>
        }
      />

      {st.pending && !followed && (
        <PendingTx
          key={st.pending.id}
          tx={st.pending}
          writable={writable}
          onDone={() => setDraft(null)}
        />
      )}

      {st.restored && !bindings && !st.pending && (
        <Callout
          tone="info"
          title="A restored backup's network settings are waiting"
          className="mb-4"
        >
          <p>
            The full backup restored here was made on {st.restored.hostname} (
            {fmtTime(st.restored.created)}) with network settings that differ
            from this host's. A restore never changes the network by itself (it
            could cut the host off), so this host kept its own. Load the
            backup's settings into the editor to review them: Review and apply
            shows every change and reverts it unless you confirm it still
            works. Or dismiss them.
          </p>
          {writable && (
            <div className="mt-2 flex gap-2">
              <Button
                size="sm"
                onClick={() => setDraft(clone(st.restored!.model))}
              >
                Load into the editor
              </Button>
              <Button
                size="sm"
                variant="ghost"
                loading={dismissRestored.isPending}
                onClick={() => dismissRestored.mutate()}
              >
                Dismiss
              </Button>
            </div>
          )}
          <ErrorBox error={dismissRestored.error} className="mt-2" />
        </Callout>
      )}

      {!st.owned && !bindings && (
        <Callout
          tone="warn"
          title="EasyIMS doesn't manage this host's network yet"
          className="mb-4"
        >
          <p>
            The settings below were read from{" "}
            {st.source === "netplan" ? "netplan" : "the running interfaces"}
            {st.netplan_files.length > 0 && (
              <>
                {" "}
                (<span className="mono">{st.netplan_files.join(", ")}</span>)
              </>
            )}
            . Review them and apply to take over: EasyIMS then writes
            systemd-networkd files, moves the netplan files aside and stops
            cloud-init from changing the network. Nothing changes until you
            confirm.
          </p>
          {st.warnings.length > 0 && (
            <ul className="mt-2 list-disc pl-5">
              {st.warnings.map((w) => (
                <li key={w}>{w}</li>
              ))}
            </ul>
          )}
        </Callout>
      )}

      {bindings && dirty && !st.pending && (
        <div className="mb-4 flex flex-wrap items-center gap-x-3 gap-y-1 rounded-md border border-line bg-surface-2 px-4 py-2 text-[12.5px] text-fg-muted">
          <span className="flex-1">
            Host network changes on the other tabs aren't applied yet. Service
            addresses are saved and applied separately, here.
          </span>
          <Button variant="ghost" size="sm" onClick={() => setTab("interfaces")}>
            Back to the network changes
          </Button>
        </div>
      )}


            {bindings ? (
        <ServiceAddresses writable={configWritable} />
      ) : (
        // A service-address change waiting for confirmation shows on every
        // tab, as it did when the card was above the tabs.
        <div className="[&:not(:empty)]:mb-4">
          <AddressTxDialog writable={configWritable} />
        </div>
      )}

      {tab === "interfaces" && (
        <InterfacesTab
          model={model}
          live={live}
          rates={rates}
          unmanaged={unmanaged}
          usedBy={usedBy}
          writable={writable}
          onEdit={(i) => setEditing({ iface: clone(i), isNew: false })}
          onManage={(l) =>
            setEditing({
              iface: {
                ...blank("ethernet"),
                name: l.name,
                mac: l.perm_mac || l.mac,
              },
              isNew: true,
            })
          }
          onToggle={(name) =>
            change((m) => {
              const f = m.interfaces.find((x) => x.name === name);
              if (f) f.enabled = !f.enabled;
            })
          }
          onDelete={(name) =>
            change((m) => {
              m.interfaces = m.interfaces.filter((x) => x.name !== name);
              m.routes = m.routes.filter((r) => r.interface !== name);
              for (const f of m.interfaces) {
                if (f.members) f.members = f.members.filter((x) => x !== name);
              }
            })
          }
        />
      )}
      {tab === "routes" && (
        <RoutesTab
          model={model}
          st={st}
          writable={writable}
          onEdit={(route, index) =>
            setRouteEdit({ route: clone(route), index })
          }
          onEditPool={(route, index) =>
            setRouteEdit({ route: clone(route), index, pool: true })
          }
          onDelete={(index) => change((m) => void m.routes.splice(index, 1))}
        />
      )}
      {tab === "dns" && (
        <DNSTab
          model={model}
          writable={writable}
          onEdit={(i) => setEditing({ iface: clone(i), isNew: false })}
        />
      )}
      {tab === "firewall" && (
        <FirewallTab
          model={model}
          st={st}
          writable={writable}
          onChange={(fn) => change((m) => fn(m))}
        />
      )}
      {tab === "routing" && (
        <RoutingTab
          model={model}
          st={st}
          writable={writable}
          canAdvanced={can("config.advanced")}
          rotate={search.rotate}
          onRotateDone={clearRotate}
          onChange={(fn) => change(fn)}
          onDraft={(m) => setDraft(m)}
          onReview={(m) => setReviewing(m ?? draft ?? st.model)}
        />
      )}
      {tab === "history" && <HistoryTab />}

      {(dirty || (!st.owned && writable)) && !st.pending && !bindings && (
        <PageActionBar>
          <span className="text-sm">
            {dirty
              ? "You have changes that aren't applied yet."
              : "Apply to let EasyIMS manage the network."}
          </span>
          {dirty && (
            <Button variant="ghost" size="sm" onClick={() => setDraft(null)}>
              Discard
            </Button>
          )}
          <Button
            variant="primary"
            size="sm"
            onClick={() => setReviewing(draft ?? st.model)}
            disabled={!writable}
          >
            Review and apply
          </Button>
        </PageActionBar>
      )}
      {editing && (
        <InterfaceDialog
          initial={editing.iface}
          isNew={editing.isNew}
          model={model}
          live={live}
          onClose={() => setEditing(null)}
          onSave={(f, oldName) =>
            change((m) => {
              const i = m.interfaces.findIndex((x) => x.name === oldName);
              if (i >= 0) m.interfaces[i] = f;
              else m.interfaces.push(f);
              if (oldName && oldName !== f.name) {
                for (const r of m.routes)
                  if (r.interface === oldName) r.interface = f.name;
                for (const x of m.interfaces) {
                  if (x.parent === oldName) x.parent = f.name;
                  if (x.members)
                    x.members = x.members.map((y) =>
                      y === oldName ? f.name : y,
                    );
                }
              }
              // Membership lives on the bridge/bond: a port leaves any other master.
              for (const mem of f.members ?? []) {
                for (const x of m.interfaces) {
                  if (x.name !== f.name && x.members?.includes(mem))
                    x.members = x.members.filter((y) => y !== mem);
                }
              }
            })
          }
        />
      )}
      {routeEdit?.pool && (
        <UEPoolDialog
          initial={routeEdit.route}
          model={model}
          st={st}
          onClose={() => setRouteEdit(null)}
          onSave={(r) =>
            change((m) => {
              if (routeEdit.index >= 0) m.routes[routeEdit.index] = r;
              else m.routes.push(r);
            })
          }
        />
      )}
      {routeEdit && !routeEdit.pool && (
        <RouteDialog
          initial={routeEdit.route}
          model={model}
          onClose={() => setRouteEdit(null)}
          onSave={(r) =>
            change((m) => {
              if (routeEdit.index >= 0) m.routes[routeEdit.index] = r;
              else m.routes.push(r);
            })
          }
        />
      )}
      {reviewing && (
        <ReviewDialog
          model={reviewing}
          onClose={() => setReviewing(null)}
          onApplied={() => {
            setReviewing(null);
          }}
        />
      )}
    </Page>
    </SectionLayout>
  );
}

// ----- Interfaces -----

function stateTone(l?: Link): "ok" | "warn" | "err" | "neutral" {
  if (!l) return "neutral";
  if (l.setup === "failed" || l.setup === "linger") return "err";
  if (!l.up) return "neutral";
  if (l.oper_state === "up" || l.oper_state === "unknown") return "ok";
  return "warn";
}

function InterfacesTab({
  model,
  live,
  rates,
  unmanaged,
  usedBy,
  writable,
  onEdit,
  onManage,
  onToggle,
  onDelete,
}: {
  model: Model;
  live: Map<string, Link>;
  rates: Record<string, { rx: number; tx: number }>;
  unmanaged: Link[];
  usedBy: (addr: string) => string[];
  writable: boolean;
  onEdit: (i: Iface) => void;
  onManage: (l: Link) => void;
  onToggle: (name: string) => void;
  onDelete: (name: string) => void;
}) {
  const master = (n: string) =>
    model.interfaces.find((f) => f.members?.includes(n))?.name;
  return (
    <>
      {/* Below 768 px of card width the MTU moves under the state and
          receive and send share one column, so nothing scrolls sideways. */}
      <Card className="@container">
        <Table>
          <thead>
            <tr>
              <Th>Interface</Th>
              <Th>Type</Th>
              <Th>State</Th>
              <Th>Addresses</Th>
              <Th className="hidden @3xl:table-cell">MTU</Th>
              <Th className="hidden text-right @3xl:table-cell">Receive</Th>
              <Th className="hidden text-right @3xl:table-cell">Send</Th>
              <Th className="text-right @3xl:hidden">Traffic</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {model.interfaces.map((f) => {
              const l = live.get(f.name);
              const dyn = (l?.addresses ?? []).filter(
                (a) =>
                  a.dynamic &&
                  a.scope === "global" &&
                  !f.addresses.includes(a.cidr),
              );
              const m = master(f.name);
              return (
                <tr key={f.name} className="group">
                  <Td>
                    <button className="text-left" onClick={() => onEdit(f)}>
                      <div className="mono font-medium text-fg hover:text-accent">
                        {f.name}
                      </div>
                      {f.description && (
                        <div className="text-xs text-fg-subtle">
                          {f.description}
                        </div>
                      )}
                    </button>
                  </Td>
                  <Td>
                    <Badge>{kindLabel[f.kind]}</Badge>
                    {transitBadge(model, f.name) && (
                      <Badge tone="info" className="ml-1.5">
                        {transitBadge(model, f.name)}
                      </Badge>
                    )}
                    {f.kind === "vlan" && (
                      <span className="ml-1.5 text-xs text-fg-muted">
                        {f.vlan_id} on <span className="mono">{f.parent}</span>
                      </span>
                    )}
                    {(f.kind === "bond" || f.kind === "bridge") && (
                      <span className="ml-1.5 text-xs text-fg-muted mono">
                        {(f.members ?? []).join(", ") || "no ports"}
                      </span>
                    )}
                  </Td>
                  <Td>
                    <span className="inline-flex items-center gap-1.5 text-[13px]">
                      <Dot tone={stateTone(l)} />
                      {!f.enabled
                        ? "disabled"
                        : l
                          ? `${l.oper_state}${l.setup && l.setup !== "configured" ? ` · ${l.setup}` : ""}`
                          : "not created yet"}
                    </span>
                    {l && l.speed_mbps > 0 && (
                      <div className="text-xs text-fg-subtle">
                        {l.speed_mbps} Mb/s
                      </div>
                    )}
                    <div className="text-xs text-fg-subtle @3xl:hidden">
                      MTU {f.mtu || l?.mtu || "—"}
                    </div>
                  </Td>
                  <Td>
                    {m ? (
                      <span className="text-xs text-fg-muted">
                        port of <span className="mono">{m}</span>
                      </span>
                    ) : (
                      <div className="space-y-0.5">
                        {f.addresses.map((a) => (
                          <div key={a} className="mono text-[12.5px]">
                            {a}{" "}
                            {usedBy(a).length > 0 && (
                              <span className="font-sans text-[11px] text-accent">
                                {usedBy(a).join(", ")}
                              </span>
                            )}
                          </div>
                        ))}
                        {dyn.map((a) => (
                          <div
                            key={a.cidr}
                            className="mono text-[12.5px] text-fg-muted"
                          >
                            {a.cidr}{" "}
                            <span className="font-sans text-[11px]">
                              (auto)
                            </span>
                          </div>
                        ))}
                        {(f.dhcp4 || f.dhcp6) && (
                          <div className="text-xs text-fg-subtle">
                            DHCP
                            {f.dhcp4 && f.dhcp6
                              ? "v4/v6"
                              : f.dhcp4
                                ? "v4"
                                : "v6"}
                          </div>
                        )}
                        {f.gateway4 && (
                          <div className="text-xs text-fg-subtle">
                            gateway {f.gateway4}
                          </div>
                        )}
                      </div>
                    )}
                  </Td>
                  <Td className="hidden text-[13px] @3xl:table-cell">
                    {f.mtu || l?.mtu || "—"}
                  </Td>
                  <Td className="hidden text-right text-[13px] tabular-nums @3xl:table-cell">
                    {rate(rates[f.name]?.rx)}
                  </Td>
                  <Td className="hidden text-right text-[13px] tabular-nums @3xl:table-cell">
                    {rate(rates[f.name]?.tx)}
                  </Td>
                  <Td className="whitespace-nowrap text-right text-[13px] tabular-nums @3xl:hidden">
                    <div className="flex items-center justify-end gap-1">
                      <ArrowDown
                        className="size-3 text-fg-subtle"
                        aria-label="Receive"
                      />
                      {rate(rates[f.name]?.rx)}
                    </div>
                    <div className="flex items-center justify-end gap-1">
                      <ArrowUp
                        className="size-3 text-fg-subtle"
                        aria-label="Send"
                      />
                      {rate(rates[f.name]?.tx)}
                    </div>
                  </Td>
                  <Td className="w-8">
                    {writable && (
                      <Menu
                        trigger={
                          <Button
                            variant="ghost"
                            size="sm"
                            aria-label={`Actions for ${f.name}`}
                          >
                            <MoreHorizontal className="size-4" />
                          </Button>
                        }
                      >
                        <MenuItem onSelect={() => onEdit(f)}>Edit</MenuItem>
                        <MenuItem onSelect={() => onToggle(f.name)}>
                          {f.enabled ? "Disable" : "Enable"}
                        </MenuItem>
                        <MenuItem danger onSelect={() => onDelete(f.name)}>
                          {f.kind === "ethernet" ? "Stop managing" : "Delete"}
                        </MenuItem>
                      </Menu>
                    )}
                  </Td>
                </tr>
              );
            })}
          </tbody>
        </Table>
      </Card>
      {unmanaged.length > 0 && (
        <Card className="mt-4">
          <CardHeader
            title="Other network ports"
            description="Physical interfaces EasyIMS doesn't configure. Manage one to give it addresses or use it in a bond, bridge or VLAN."
          />
          <Table>
            <tbody>
              {unmanaged.map((l) => (
                <tr key={l.name}>
                  <Td className="mono">{l.name}</Td>
                  <Td className="mono text-[12.5px] text-fg-muted">
                    {l.perm_mac || l.mac}
                  </Td>
                  <Td className="text-[13px]">
                    <Dot tone={stateTone(l)} /> {l.oper_state}
                  </Td>
                  <Td className="mono text-[12.5px]">
                    {l.addresses.map((a) => a.cidr).join(", ")}
                  </Td>
                  <Td className="w-24 text-right">
                    {writable && (
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => onManage(l)}
                      >
                        Manage
                      </Button>
                    )}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        </Card>
      )}
    </>
  );
}

function ListField({
  label,
  hint,
  value,
  onChange,
  placeholder,
}: {
  label: string;
  hint?: string;
  value: string[];
  onChange: (v: string[]) => void;
  placeholder?: string;
}) {
  const [text, setText] = useState(value.join("\n"));
  return (
    <Field label={label} hint={hint}>
      <Textarea
        className="mono min-h-[68px] text-[12.5px]"
        // The list can change outside the box (the "Use the UE pool
        // routes" link, Discard): show it rather than the old text.
        value={listText(text, value)}
        placeholder={placeholder}
        onChange={(e) => {
          setText(e.target.value);
          onChange(parseList(e.target.value));
        }}
      />
    </Field>
  );
}

function InterfaceDialog({
  initial,
  isNew,
  model,
  live,
  onClose,
  onSave,
}: {
  initial: Iface;
  isNew: boolean;
  model: Model;
  live: Map<string, Link>;
  onClose: () => void;
  onSave: (f: Iface, oldName: string) => void;
}) {
  const [f, setF] = useState<Iface>(initial);
  const set = (fn: (x: Iface) => void) =>
    setF((cur) => {
      const n = clone(cur);
      fn(n);
      return n;
    });
  const others = model.interfaces.filter((x) => x.name !== initial.name);
  const masterOf = others.find((x) => x.members?.includes(f.name));
  const portCandidates = others.filter(
    (x) =>
      (f.kind === "bond"
        ? x.kind === "ethernet"
        : x.kind !== "bridge" && x.kind !== "dummy") &&
      x.addresses.length === 0 &&
      !x.dhcp4 &&
      !x.dhcp6,
  );
  const parents = others.filter(
    (x) => x.kind === "ethernet" || x.kind === "bond" || x.kind === "bridge",
  );
  const l = live.get(initial.name);
  const err = !/^[a-zA-Z][a-zA-Z0-9_.-]{0,14}$/.test(f.name)
    ? "A letter, then up to 14 letters, digits, '.', '_' or '-'"
    : others.some((x) => x.name === f.name)
      ? "Another interface has this name"
      : undefined;

  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={
        isNew
          ? `New ${kindLabel[f.kind].toLowerCase()} interface`
          : `Edit ${initial.name}`
      }
      description="Changes are collected and applied together when you choose Review and apply."
      wide
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={!!err}
            onClick={() => {
              onSave(f, isNew ? "" : initial.name);
              onClose();
            }}
          >
            {isNew ? "Add" : "Save"}
          </Button>
        </>
      }
    >
      <div className="space-y-5">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Name" error={f.name ? err : undefined}>
            <Input
              className="mono"
              value={f.name}
              disabled={f.kind === "ethernet" && !isNew}
              placeholder={
                {
                  dummy: "ims0",
                  vlan: "vlan100",
                  bridge: "br0",
                  bond: "bond0",
                  ethernet: "eth0",
                }[f.kind]
              }
              onChange={(e) =>
                set((x) => void (x.name = e.target.value.trim()))
              }
            />
          </Field>
          <Field label="Description">
            <Input
              value={f.description ?? ""}
              onChange={(e) =>
                set((x) => void (x.description = e.target.value))
              }
            />
          </Field>
          <Field label="MTU" hint="Empty keeps the default">
            <Input
              type="number"
              value={f.mtu || ""}
              onChange={(e) =>
                set((x) => void (x.mtu = parseInt(e.target.value, 10) || 0))
              }
            />
          </Field>
          <Field label="State">
            <div className="pt-1">
              <Switch
                checked={f.enabled}
                onCheckedChange={(v) => set((x) => void (x.enabled = v))}
                label={f.enabled ? "Enabled" : "Disabled"}
              />
            </div>
          </Field>
          {f.kind === "ethernet" && (
            <Field
              label="Keep this name for MAC"
              hint="Pins the name to the card, so it survives hardware changes"
            >
              <Input
                className="mono"
                value={f.mac ?? ""}
                placeholder={l?.perm_mac || l?.mac}
                onChange={(e) =>
                  set((x) => void (x.mac = e.target.value.trim().toLowerCase()))
                }
              />
            </Field>
          )}
          {f.kind === "vlan" && (
            <>
              <Field label="Parent interface">
                <Select
                  value={f.parent ?? ""}
                  onChange={(e) => set((x) => void (x.parent = e.target.value))}
                >
                  <option value="">Choose…</option>
                  {parents.map((p) => (
                    <option key={p.name} value={p.name}>
                      {p.name}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label="VLAN ID">
                <Input
                  type="number"
                  min={1}
                  max={4094}
                  value={f.vlan_id || ""}
                  onChange={(e) =>
                    set(
                      (x) =>
                        void (x.vlan_id = parseInt(e.target.value, 10) || 0),
                    )
                  }
                />
              </Field>
            </>
          )}
        </div>

        {(f.kind === "bond" || f.kind === "bridge") && (
          <div className="space-y-3">
            <Field
              label="Ports"
              hint={
                portCandidates.length === 0
                  ? "No free interfaces: an interface must have no addresses to become a port."
                  : "Ports carry no addresses of their own."
              }
            >
              <div className="flex flex-wrap gap-3 pt-1">
                {portCandidates.map((p) => (
                  <label
                    key={p.name}
                    className="inline-flex items-center gap-1.5 text-sm"
                  >
                    <input
                      type="checkbox"
                      checked={f.members?.includes(p.name) ?? false}
                      onChange={(e) =>
                        set((x) => {
                          const s = new Set(x.members ?? []);
                          if (e.target.checked) s.add(p.name);
                          else s.delete(p.name);
                          x.members = [...s];
                        })
                      }
                    />
                    <span className="mono">{p.name}</span>
                  </label>
                ))}
              </div>
            </Field>
            {f.kind === "bridge" && (
              <Switch
                checked={f.bridge?.stp ?? false}
                onCheckedChange={(v) =>
                  set((x) => void (x.bridge = { stp: v }))
                }
                label="Spanning tree (STP)"
              />
            )}
            {f.kind === "bond" && f.bond && (
              <div className="grid gap-4 sm:grid-cols-2">
                <Field label="Mode">
                  <Select
                    value={f.bond.mode}
                    onChange={(e) =>
                      set((x) => void (x.bond!.mode = e.target.value))
                    }
                  >
                    {[
                      "active-backup",
                      "802.3ad",
                      "balance-rr",
                      "balance-xor",
                      "broadcast",
                      "balance-tlb",
                      "balance-alb",
                    ].map((m) => (
                      <option key={m}>{m}</option>
                    ))}
                  </Select>
                </Field>
                <Field label="Link monitor interval (ms)">
                  <Input
                    type="number"
                    value={f.bond.mii_monitor_ms ?? 0}
                    onChange={(e) =>
                      set(
                        (x) =>
                          void (x.bond!.mii_monitor_ms =
                            parseInt(e.target.value, 10) || 0),
                      )
                    }
                  />
                </Field>
                {f.bond.mode === "802.3ad" && (
                  <Field label="LACP rate">
                    <Select
                      value={f.bond.lacp_rate ?? ""}
                      onChange={(e) =>
                        set(
                          (x) =>
                            void (x.bond!.lacp_rate = e.target.value as
                              "slow" | "fast" | ""),
                        )
                      }
                    >
                      <option value="">default (slow)</option>
                      <option value="slow">slow</option>
                      <option value="fast">fast</option>
                    </Select>
                  </Field>
                )}
                <Field label="Transmit hash policy">
                  <Select
                    value={f.bond.transmit_hash_policy ?? ""}
                    onChange={(e) =>
                      set(
                        (x) =>
                          void (x.bond!.transmit_hash_policy = e.target
                            .value as NonNullable<
                            Iface["bond"]
                          >["transmit_hash_policy"]),
                      )
                    }
                  >
                    <option value="">default (layer2)</option>
                    {[
                      "layer2",
                      "layer2+3",
                      "layer3+4",
                      "encap2+3",
                      "encap3+4",
                    ].map((m) => (
                      <option key={m}>{m}</option>
                    ))}
                  </Select>
                </Field>
                {f.bond.mode === "active-backup" && (
                  <Field label="Primary port">
                    <Select
                      value={f.bond.primary ?? ""}
                      onChange={(e) =>
                        set((x) => void (x.bond!.primary = e.target.value))
                      }
                    >
                      <option value="">none</option>
                      {(f.members ?? []).map((m) => (
                        <option key={m}>{m}</option>
                      ))}
                    </Select>
                  </Field>
                )}
              </div>
            )}
          </div>
        )}

        {masterOf ? (
          <Callout tone="info">
            {f.name} is a port of <span className="mono">{masterOf.name}</span>;
            addresses belong on {masterOf.name}.
          </Callout>
        ) : (
          <div className="space-y-4 border-t border-line pt-4">
            <div className="flex flex-wrap gap-5">
              <Switch
                checked={f.dhcp4}
                onCheckedChange={(v) => set((x) => void (x.dhcp4 = v))}
                label="DHCPv4"
              />
              <Switch
                checked={f.dhcp6}
                onCheckedChange={(v) => set((x) => void (x.dhcp6 = v))}
                label="DHCPv6"
              />
              <Switch
                checked={f.accept_ra}
                onCheckedChange={(v) => set((x) => void (x.accept_ra = v))}
                label="IPv6 autoconfiguration (RA)"
              />
            </div>
            <div className="grid gap-4 sm:grid-cols-2">
              <ListField
                label="Static addresses"
                hint="One per line, with prefix length, e.g. 10.0.0.5/24 or 2001:db8::5/64"
                value={f.addresses}
                onChange={(v) => set((x) => void (x.addresses = v))}
                placeholder={
                  f.kind === "dummy" ? "10.250.0.1/32" : "192.0.2.10/24"
                }
              />
              <div className="space-y-4">
                <Field label="IPv4 default gateway">
                  <Input
                    className="mono"
                    value={f.gateway4 ?? ""}
                    onChange={(e) =>
                      set((x) => void (x.gateway4 = e.target.value.trim()))
                    }
                  />
                </Field>
                <Field label="IPv6 default gateway">
                  <Input
                    className="mono"
                    value={f.gateway6 ?? ""}
                    onChange={(e) =>
                      set((x) => void (x.gateway6 = e.target.value.trim()))
                    }
                  />
                </Field>
              </div>
              <ListField
                label="DNS servers"
                hint="One per line"
                value={f.dns ?? []}
                onChange={(v) => set((x) => void (x.dns = v))}
              />
              <ListField
                label="Search domains"
                hint="One per line; ~example.org routes that domain's lookups here without searching it"
                value={f.domains ?? []}
                onChange={(v) => set((x) => void (x.domains = v))}
              />
            </div>
          </div>
        )}
      </div>
    </Dialog>
  );
}

// ----- Routes -----

function RoutesTab({
  model,
  st,
  writable,
  onEdit,
  onEditPool,
  onDelete,
}: {
  model: Model;
  st: State;
  writable: boolean;
  onEdit: (r: NRoute, index: number) => void;
  onEditPool: (r: NRoute, index: number) => void;
  onDelete: (index: number) => void;
}) {
  const indexed = model.routes.map((r, i) => ({ r, i }));
  const pools = indexed.filter((x) => x.r.purpose === "ue_pool");
  const others = indexed.filter((x) => x.r.purpose !== "ue_pool");
  const gateways = model.interfaces.flatMap((f) => [
    ...(f.gateway4 ? [{ dst: "0.0.0.0/0", gw: f.gateway4, dev: f.name }] : []),
    ...(f.gateway6 ? [{ dst: "::/0", gw: f.gateway6, dev: f.name }] : []),
  ]);
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="UE pool routing"
          description="Phones get their addresses from the packet core: each UE pool lives on the Open5GS host (its UPF/PGW). Route every pool to that host so the IMS can reach the phones."
          actions={
            writable && (
              <Button
                variant="primary"
                size="sm"
                onClick={() =>
                  onEditPool(
                    { destination: "", interface: "", purpose: "ue_pool" },
                    -1,
                  )
                }
              >
                <Plus className="size-4" /> Add UE pool
              </Button>
            )
          }
        />
        <Table>
          <thead>
            <tr>
              <Th>UE pool</Th>
              <Th>Packet core host</Th>
              <Th>Interface</Th>
              <Th>Source</Th>
              <Th>Description</Th>
              <Th>Live next hop</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {pools.map(({ r, i }) => {
              // The kernel's best route for the pool: the static one, or
              // one FRR installed (proto bgp/ospf) when the pool is learned.
              const main = st.routes
                .filter(
                  (x) =>
                    x.destination === r.destination &&
                    (x.table === 254 || !x.table),
                )
                .sort((a, b) => (a.metric ?? 0) - (b.metric ?? 0));
              const best = main[0];
              const learnedNow =
                !!best && (best.protocol === "bgp" || best.protocol === "ospf");
              return (
                <tr key={i}>
                  <Td className="mono">{r.destination}</Td>
                  <Td className="mono">{r.gateway || "—"}</Td>
                  <Td className="mono">{r.interface}</Td>
                  <Td className="text-[12.5px]">
                    {r.source === "learned"
                      ? "learned"
                      : r.source === "learned-with-fallback"
                        ? r.recursive
                          ? `learned, fallback via ${r.gateway || "its gateway"} resolved through routing`
                          : "learned, static fallback"
                        : "static"}
                  </Td>
                  <Td className="text-fg-muted">{r.description}</Td>
                  <Td>
                    {best ? (
                      <span className="inline-flex items-center gap-1.5">
                        <Badge tone={learnedNow || r.source !== "learned" ? "ok" : "warn"}>
                          {learnedNow ? best.protocol.toUpperCase() : "static"}
                        </Badge>
                        <span className="mono text-[12.5px]">{best.gateway || best.interface}</span>
                        {r.source === "learned-with-fallback" && !learnedNow && (
                          <span className="text-[12px] text-fg-muted">(fallback: nothing learned)</span>
                        )}
                      </span>
                    ) : (
                      <Badge tone="warn">
                        {r.source === "learned" ? "not learned" : "not applied"}
                      </Badge>
                    )}
                  </Td>
                  <Td className="w-20 text-right whitespace-nowrap">
                    {writable && (
                      <>
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => onEditPool(r, i)}
                        >
                          Edit
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label="Delete UE pool route"
                          onClick={() => onDelete(i)}
                        >
                          <Trash2 className="size-4" />
                        </Button>
                      </>
                    )}
                  </Td>
                </tr>
              );
            })}
            {pools.length === 0 && (
              <tr>
                <Td colSpan={7} className="text-fg-muted">
                  No UE pools. Without a route, replies to phones follow the
                  default gateway.
                </Td>
              </tr>
            )}
          </tbody>
        </Table>
      </Card>
      <Card>
        <CardHeader
          title="Static routes"
          description="Routes EasyIMS configures. Default gateways are set on each interface."
          actions={
            writable && (
              <Button
                variant="primary"
                size="sm"
                onClick={() =>
                  onEdit(
                    {
                      destination: "",
                      interface: model.interfaces[0]?.name ?? "",
                    },
                    -1,
                  )
                }
              >
                <Plus className="size-4" /> Add route
              </Button>
            )
          }
        />
        <Table>
          <thead>
            <tr>
              <Th>Destination</Th>
              <Th>Gateway</Th>
              <Th>Interface</Th>
              <Th>Metric</Th>
              <Th>Table</Th>
              <Th>Description</Th>
              <Th />
            </tr>
          </thead>
          <tbody>
            {gateways.map((g) => (
              <tr key={g.dst + g.dev}>
                <Td className="mono">{g.dst}</Td>
                <Td className="mono">{g.gw}</Td>
                <Td className="mono">{g.dev}</Td>
                <Td>—</Td>
                <Td>main</Td>
                <Td className="text-fg-muted">
                  Default gateway (set on {g.dev})
                </Td>
                <Td />
              </tr>
            ))}
            {others.map(({ r, i }) => (
              <tr key={i}>
                <Td className="mono">{r.destination}</Td>
                <Td className="mono">{r.gateway || "—"}</Td>
                <Td className="mono">{r.interface}</Td>
                <Td>{r.metric || "—"}</Td>
                <Td>{r.table || "main"}</Td>
                <Td className="text-fg-muted">{r.description}</Td>
                <Td className="w-20 text-right whitespace-nowrap">
                  {writable && (
                    <>
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => onEdit(r, i)}
                      >
                        Edit
                      </Button>
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label="Delete route"
                        onClick={() => onDelete(i)}
                      >
                        <Trash2 className="size-4" />
                      </Button>
                    </>
                  )}
                </Td>
              </tr>
            ))}
            {gateways.length + others.length === 0 && (
              <tr>
                <Td colSpan={7} className="text-fg-muted">
                  No static routes.
                </Td>
              </tr>
            )}
          </tbody>
        </Table>
      </Card>
      <Card>
        <CardHeader
          title="Routing table (live)"
          description="What the kernel is using now, from every source."
        />
        <Table>
          <thead>
            <tr>
              <Th>Destination</Th>
              <Th>Gateway</Th>
              <Th>Interface</Th>
              <Th>Source</Th>
              <Th>Metric</Th>
              <Th>Table</Th>
              <Th>Origin</Th>
            </tr>
          </thead>
          <tbody>
            {st.routes.map((r, i) => (
              <tr key={i}>
                <Td className="mono text-[12.5px]">{r.destination}</Td>
                <Td className="mono text-[12.5px]">{r.gateway || "—"}</Td>
                <Td className="mono text-[12.5px]">{r.interface}</Td>
                <Td className="mono text-[12.5px]">{r.source || "—"}</Td>
                <Td>{r.metric}</Td>
                <Td>{r.table === 254 ? "main" : r.table}</Td>
                <Td>
                  <Badge>{r.protocol}</Badge>
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      </Card>
    </div>
  );
}

/** ifaceFor picks the managed interface that reaches addr directly: one
 * whose static subnet, else whose live (e.g. DHCP) subnet, contains it. */
function ifaceFor(model: Model, st: State, addr: string): string {
  const inPrefix = (cidr: string) => {
    const [net, bits] = cidr.split("/");
    const a = v4(addr);
    const n = v4(net);
    const b = Number(bits);
    if (a === null || n === null || !(b >= 0 && b <= 32)) return false;
    const mask = b === 0 ? 0 : (~0 << (32 - b)) >>> 0;
    return (a & mask) >>> 0 === (n & mask) >>> 0;
  };
  for (const f of model.interfaces) {
    if (f.addresses.some(inPrefix)) return f.name;
  }
  for (const l of st.links) {
    if (
      model.interfaces.some((f) => f.name === l.name) &&
      (l.addresses ?? []).some((x) => x.family === 4 && inPrefix(x.cidr))
    )
      return l.name;
  }
  return "";
}

function v4(s: string): number | null {
  const p = s.trim().split(".");
  if (p.length !== 4) return null;
  let n = 0;
  for (const x of p) {
    if (!/^\d{1,3}$/.test(x) || Number(x) > 255) return null;
    n = n * 256 + Number(x);
  }
  return n >>> 0;
}

function UEPoolDialog({
  initial,
  model,
  st,
  onClose,
  onSave,
}: {
  initial: NRoute;
  model: Model;
  st: State;
  onClose: () => void;
  onSave: (r: NRoute) => void;
}) {
  const [pool, setPool] = useState(initial.destination);
  const [via, setVia] = useState(initial.gateway ?? "");
  const [desc, setDesc] = useState(initial.description ?? "Open5GS");
  const [source, setSource] = useState<NonNullable<NRoute["source"]>>(
    initial.source || "static",
  );
  const [recursive, setRecursive] = useState(initial.recursive ?? false);
  const resolves = recursive && source === "learned-with-fallback";
  const auto = resolves ? "" : ifaceFor(model, st, via);
  const [pick, setPick] = useState(initial.interface);
  const iface = auto || pick;
  const viaOK = v4(via) !== null;
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={initial.destination ? "Edit UE pool route" : "Add a UE pool"}
      description="Traffic for the pool goes to the packet core host that owns it."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={!pool.includes("/") || !viaOK || !iface}
            onClick={() => {
              onSave({
                ...initial,
                destination: pool,
                gateway: via,
                interface: iface,
                on_link: auto || resolves ? undefined : true,
                recursive: resolves ? true : undefined,
                metric: resolves ? undefined : initial.metric,
                table: resolves ? undefined : initial.table,
                description: desc,
                purpose: "ue_pool",
                source: source === "static" ? undefined : source,
              });
              onClose();
            }}
          >
            Save
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <Field
          label="UE pool"
          hint="The address pool the core gives phones, in CIDR form (in Open5GS: the session subnet of the SMF/UPF), e.g. 10.45.0.0/16"
        >
          <Input
            className="mono"
            value={pool}
            onChange={(e) => setPool(e.target.value.trim())}
            autoFocus
          />
        </Field>
        <Field
          label="Packet core host"
          hint="Address of the Open5GS host (UPF/PGW) that owns the pool, reachable from this host"
        >
          <Input
            className="mono"
            value={via}
            onChange={(e) => setVia(e.target.value.trim())}
          />
        </Field>
        {viaOK && resolves && (
          <p className="text-[12.5px] text-fg-muted">
            Resolved through the routing table; the interface below only says
            where the route is listed.
          </p>
        )}
        {viaOK && auto && (
          <p className="text-[12.5px] text-fg-muted">
            Reached through <span className="mono text-fg">{auto}</span>.
          </p>
        )}
        {viaOK && !auto && (
          <Field
            label="Interface"
            hint={
              resolves
                ? "Where the route is listed; the gateway itself is resolved through routing."
                : "No interface is on that host's subnet. Pick the one to send through; the route is marked on-link."
            }
          >
            <Select value={pick} onChange={(e) => setPick(e.target.value)}>
              <option value="">Choose…</option>
              {model.interfaces.map((f) => (
                <option key={f.name}>{f.name}</option>
              ))}
            </Select>
          </Field>
        )}
        <Field
          label="Route source"
          hint={
            !model.routing
              ? "Learned sources need dynamic routing (Network, Dynamic routing)."
              : source === "learned"
                ? "Only a route learned over OSPF or BGP; no static route. The host's import policy, or a BGP neighbor's own, must accept the pool."
                : source === "learned-with-fallback"
                  ? "A learned route wins; this static route (distance 250) is used while none is learned."
                  : "This static route to the packet core host."
          }
        >
          <Select
            value={source}
            onChange={(e) => {
              const v = e.target.value as typeof source;
              setSource(v);
              if (v !== "learned-with-fallback") setRecursive(false);
            }}
          >
            <option value="static">Static</option>
            <option value="learned" disabled={!model.routing}>
              Learned (OSPF/BGP)
            </option>
            <option value="learned-with-fallback" disabled={!model.routing}>
              Learned, static fallback
            </option>
          </Select>
        </Field>
        {source === "learned-with-fallback" && (
          <div className="space-y-1">
            <div className="flex items-center gap-2">
              <Switch
                checked={recursive}
                onCheckedChange={setRecursive}
                label="Resolve the gateway through routing"
              />
              <span className="text-[13px] font-medium">
                Resolve the gateway through routing
              </span>
            </div>
            <p className="text-[12.5px] text-fg-muted">
              {recursive
                ? "The gateway is not on a subnet of this host but is reached through a learned route, such as a high-availability core's floating UPF address learned over OSPF. FRR holds the fallback and follows that address to whichever node announces it. No on-link, metric or table; while FRR is stopped the pool has no fallback."
                : "Turn on when the gateway is not on a subnet of this host but is learned through routing (a high-availability core's floating UPF address)."}
            </p>
          </div>
        )}
        <Field label="Description">
          <Input value={desc} onChange={(e) => setDesc(e.target.value)} />
        </Field>
      </div>
    </Dialog>
  );
}

function RouteDialog({
  initial,
  model,
  onClose,
  onSave,
}: {
  initial: NRoute;
  model: Model;
  onClose: () => void;
  onSave: (r: NRoute) => void;
}) {
  const [r, setR] = useState<NRoute>(initial);
  const set = (fn: (x: NRoute) => void) =>
    setR((cur) => {
      const n = { ...cur };
      fn(n);
      return n;
    });
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={initial.destination ? "Edit route" : "Add route"}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={!r.destination || !r.interface}
            onClick={() => {
              onSave(r);
              onClose();
            }}
          >
            Save
          </Button>
        </>
      }
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <Field
          label="Destination"
          hint="CIDR, e.g. 192.168.50.0/24. UE pools have their own card above."
        >
          <Input
            className="mono"
            value={r.destination}
            onChange={(e) =>
              set((x) => void (x.destination = e.target.value.trim()))
            }
          />
        </Field>
        <Field label="Gateway" hint="Empty for a directly connected route">
          <Input
            className="mono"
            value={r.gateway ?? ""}
            onChange={(e) =>
              set((x) => void (x.gateway = e.target.value.trim()))
            }
          />
        </Field>
        <Field label="Interface">
          <Select
            value={r.interface}
            onChange={(e) => set((x) => void (x.interface = e.target.value))}
          >
            {model.interfaces.map((f) => (
              <option key={f.name}>{f.name}</option>
            ))}
          </Select>
        </Field>
        <Field label="Metric" hint="Lower wins; empty for the default">
          <Input
            type="number"
            value={r.metric || ""}
            onChange={(e) =>
              set((x) => void (x.metric = parseInt(e.target.value, 10) || 0))
            }
          />
        </Field>
        <Field label="Routing table" hint="Empty for main">
          <Input
            type="number"
            value={r.table || ""}
            onChange={(e) =>
              set((x) => void (x.table = parseInt(e.target.value, 10) || 0))
            }
          />
        </Field>
        <Field label="Description">
          <Input
            value={r.description ?? ""}
            onChange={(e) => set((x) => void (x.description = e.target.value))}
          />
        </Field>
        <Switch
          checked={r.on_link ?? false}
          onCheckedChange={(v) => set((x) => void (x.on_link = v))}
          label="Gateway is on-link (not in a local subnet)"
        />
      </div>
    </Dialog>
  );
}

// ----- DNS -----

function DNSTab({
  model,
  writable,
  onEdit,
}: {
  model: Model;
  writable: boolean;
  onEdit: (i: Iface) => void;
}) {
  return (
    <Card>
      <CardHeader
        title="Upstream DNS"
        description="Name servers and search domains learned per interface (systemd-resolved). The IMS and EPC zones are served by EasyIMS's own DNS server, set up in IMS setup."
      />
      <Table>
        <thead>
          <tr>
            <Th>Interface</Th>
            <Th>Name servers</Th>
            <Th>Search domains</Th>
            <Th />
          </tr>
        </thead>
        <tbody>
          {model.interfaces
            .filter((f) => f.kind !== "dummy" || (f.dns?.length ?? 0) > 0)
            .map((f) => (
              <tr key={f.name}>
                <Td className="mono">{f.name}</Td>
                <Td className="mono text-[12.5px]">
                  {(f.dns ?? []).join(", ") ||
                    (f.dhcp4 || f.dhcp6 ? "from DHCP" : "—")}
                </Td>
                <Td className="mono text-[12.5px]">
                  {(f.domains ?? []).join(" ") || "—"}
                </Td>
                <Td className="w-16 text-right">
                  {writable && (
                    <Button variant="ghost" size="sm" onClick={() => onEdit(f)}>
                      Edit
                    </Button>
                  )}
                </Td>
              </tr>
            ))}
        </tbody>
      </Table>
    </Card>
  );
}

// ----- History -----

const txTone = {
  pending: "info",
  committed: "ok",
  rolled_back: "warn",
  failed: "err",
} as const;
const txLabel = {
  pending: "waiting",
  committed: "kept",
  rolled_back: "reverted",
  failed: "failed",
} as const;

function HistoryTab() {
  const { data, error, isLoading } = useLiveQuery({
    topic: "status:network-tx",
    queryKey: ["network-tx"],
    queryFn: () => unwrap(api.GET("/network/transactions")),
    refetchInterval: 5000,
  });
  if (isLoading) return <Spinner />;
  if (error) return <ErrorBox error={error} />;
  if (!data?.length)
    return (
      <Empty
        icon={<History className="size-5" />}
        title="No network changes yet"
      >
        Every change EasyIMS makes is listed here.
      </Empty>
    );
  return (
    <Card>
      <Table>
        <thead>
          <tr>
            <Th>When</Th>
            <Th>Change</Th>
            <Th>Result</Th>
          </tr>
        </thead>
        <tbody>
          {data.map((t) => (
            <tr key={t.id}>
              <Td className="whitespace-nowrap text-[13px]">
                {fmtTime(t.created)}
              </Td>
              <Td className="text-[13px]">{t.summary}</Td>
              <Td className="text-[13px]">
                <Badge tone={txTone[t.status]}>{txLabel[t.status]}</Badge>
                {t.reason && (
                  <div className="mt-0.5 text-xs text-fg-muted">{t.reason}</div>
                )}
              </Td>
            </tr>
          ))}
        </tbody>
      </Table>
    </Card>
  );
}

// ----- Review, apply, confirm -----

function ReviewDialog({
  model,
  onClose,
  onApplied,
}: {
  model: Model;
  onClose: () => void;
  onApplied: () => void;
}) {
  const qc = useQueryClient();
  const [ack, setAck] = useState(false);
  const [timeout, setTimeout_] = useState(180);
  const [diff, setDiff] = useState<Preview["files"][number] | null>(null);
  const {
    data: p,
    error,
    isLoading,
  } = useQuery({
    queryKey: ["network-preview", JSON.stringify(model)],
    queryFn: () => unwrap(api.POST("/network/preview", { body: model })),
  });
  const apply = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/network/apply", {
          body: { model, acknowledge: ack, timeout_sec: timeout },
        }),
      ),
    onSuccess: (tx) => {
      markChangeMine(tx.id);
      void qc.invalidateQueries({ queryKey: ["network"] });
      onApplied();
    },
  });
  const blocked =
    !p ||
    p.problems.length > 0 ||
    (p.warnings.length > 0 && !ack) ||
    !p.changed;
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title="Review network changes"
      description="EasyIMS applies the change, then waits for you to confirm that this page still works. Without confirmation it puts the previous settings back."
      wide
      footer={
        <>
          <span className="mr-auto flex items-center gap-2 text-[13px] text-fg-muted">
            Revert unless confirmed within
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
          </span>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={blocked || apply.isPending}
            onClick={() => apply.mutate()}
          >
            {apply.isPending ? "Applying…" : "Apply"}
          </Button>
        </>
      }
    >
      {isLoading && <Spinner />}
      {error && <ErrorBox error={error} />}
      {apply.error && <ErrorBox error={apply.error} className="mb-3" />}
      {p && (
        <div className="space-y-4">
          {p.problems.length > 0 && (
            <Callout tone="err" title="Fix these first">
              <ul className="list-disc pl-5">
                {p.problems.map((x) => (
                  <li key={x}>{x}</li>
                ))}
              </ul>
            </Callout>
          )}
          {p.warnings.length > 0 && (
            <Callout tone="warn" title="Check before applying">
              <ul className="list-disc pl-5">
                {p.warnings.map((x) => (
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
          {p.takeover && (
            <Callout tone="info">
              This first change also takes over from netplan: its files are
              moved aside and cloud-init stops managing the network.
            </Callout>
          )}
          {!p.changed && p.problems.length === 0 && (
            <Callout tone="info">Nothing would change.</Callout>
          )}
          {p.routing && <RoutingReview r={p.routing} model={model} />}
          {p.files.length > 0 && (
            <div className="overflow-hidden rounded-md border border-line">
              <Table>
                <tbody>
                  {p.files.map((f) => (
                    <tr key={f.name}>
                      <Td className="mono text-[12.5px]">{f.path}</Td>
                      <Td>
                        <Badge
                          tone={
                            f.status === "added"
                              ? "ok"
                              : f.status === "removed"
                                ? "err"
                                : f.status === "changed"
                                  ? "warn"
                                  : "neutral"
                          }
                        >
                          {f.status}
                        </Badge>
                      </Td>
                      <Td className="w-16 text-right">
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => setDiff(f)}
                        >
                          View
                        </Button>
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            </div>
          )}
          {(p.plan.delete.length > 0 || p.plan.reconfigure.length > 0) && (
            <p className="text-[13px] text-fg-muted">
              {p.plan.delete.length > 0 && (
                <>
                  Removed and recreated:{" "}
                  <span className="mono">{p.plan.delete.join(", ")}</span>.{" "}
                </>
              )}
              Reconfigured:{" "}
              <span className="mono">{p.plan.reconfigure.join(", ")}</span>.
            </p>
          )}
        </div>
      )}
      <Dialog
        open={!!diff}
        onOpenChange={(v) => !v && setDiff(null)}
        title={diff?.name}
        full
      >
        {diff && (
          <div className="h-[70vh]">
            <Suspense fallback={<Spinner />}>
              <DiffViewer
                original={diff.before}
                modified={diff.after}
                language={diff.name === "frr.conf" ? "frr" : "ini"}
                path={diff.name}
              />
            </Suspense>
          </div>
        )}
      </Dialog>
    </Dialog>
  );
}

function PendingTx({
  tx,
  writable,
  onDone,
}: {
  tx: Tx;
  writable: boolean;
  onDone: () => void;
}) {
  const qc = useQueryClient();
  const deadline = useMemo(
    () => new Date(tx.deadline).getTime(),
    [tx.deadline],
  );
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(t);
  }, []);
  const left = Math.max(0, Math.round((deadline - now) / 1000));
  const done = () => {
    void qc.invalidateQueries({ queryKey: ["network"] });
    void qc.invalidateQueries({ queryKey: ["network-tx"] });
    onDone();
  };
  const keep = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/network/transactions/{id}/confirm", {
          params: { path: { id: tx.id } },
        }),
      ),
    onSuccess: done,
  });
  const revert = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/network/transactions/{id}/revert", {
          params: { path: { id: tx.id } },
        }),
      ),
    onSuccess: done,
  });
  const failed = (tx.links ?? []).filter((l) => l.setup === "failed");
  // Another session's change can be hidden in this tab; a banner stays.
  const [hidden, setHidden] = useState(false);
  const mine = isChangeMine(tx.id);
  const who = tx.actor_name || "someone";
  const title = mine
    ? "Keep these network settings?"
    : "A network change from another session is waiting for confirmation";
  const origin = (
    <p className="text-[12.5px] text-fg-muted">
      Started by <span className="font-medium text-fg">{who}</span>{" "}
      {mine ? "in this browser" : "from another session"} at{" "}
      {fmtTime(tx.created)} ({fmtRelative(tx.created)}) · reverts in{" "}
      <span className="font-semibold tabular-nums">{left}s</span>
    </p>
  );
  if (hidden)
    return (
      <Callout tone="warn" title={title} className="mb-4">
        {origin}
        <Button
          className="mt-2"
          size="sm"
          variant="outline"
          onClick={() => setHidden(false)}
        >
          Show the change
        </Button>
      </Callout>
    );
  return (
    <Dialog
      open
      onOpenChange={(o) => !o && !mine && setHidden(true)}
      title={title}
      description={tx.summary}
      footer={
        <>
          {!mine && (
            <Button
              variant="ghost"
              className="mr-auto"
              onClick={() => setHidden(true)}
            >
              Leave it pending
            </Button>
          )}
          {writable && (
            <>
              <Button
                variant="outline"
                disabled={revert.isPending || keep.isPending}
                onClick={() => revert.mutate()}
              >
                Revert now
              </Button>
              <Button
                variant="primary"
                disabled={keep.isPending || revert.isPending || left === 0}
                onClick={() => keep.mutate()}
              >
                Keep the new settings
              </Button>
            </>
          )}
        </>
      }
    >
      <div className="space-y-3 text-sm">
        {origin}
        <div className="flex items-center gap-3">
          <ShieldAlert className="size-8 shrink-0 text-warn" />
          {mine ? (
            <p>
              The change is applied. If this page still works, keep it.
              Otherwise it is reverted automatically in{" "}
              <span className="font-semibold tabular-nums">{left}s</span>.
            </p>
          ) : (
            <p>
              This change was not made in this browser: {who} applied it and it
              waits for someone to confirm it. If you don't know about it,
              leave it pending: it is reverted automatically in{" "}
              <span className="font-semibold tabular-nums">{left}s</span>.
            </p>
          )}
        </div>
        {failed.length > 0 && (
          <Callout tone="err" title="Some interfaces failed to configure">
            <span className="mono">{failed.map((l) => l.name).join(", ")}</span>
          </Callout>
        )}
        {(tx.errors ?? []).length > 0 && (
          <Callout tone="warn" title="systemd-networkd reported">
            <ul className="mono list-disc pl-5 text-[12px]">
              {tx.errors!.map((e, i) => (
                <li key={i}>{e}</li>
              ))}
            </ul>
          </Callout>
        )}
        {(tx.links ?? []).length > 0 && (
          <div className="flex flex-wrap gap-2">
            {tx
              .links!.filter((l) => l.name !== "lo")
              .map((l) => (
                <span
                  key={l.name}
                  className={cn(
                    "inline-flex items-center gap-1.5 rounded border border-line px-2 py-0.5 text-[12.5px]",
                  )}
                >
                  <Dot tone={stateTone(l)} />
                  <span className="mono">{l.name}</span>
                  <span className="text-fg-muted">
                    {l.setup || l.oper_state}
                  </span>
                </span>
              ))}
          </div>
        )}
        {tx.routing && <PendingRouting tx={tx} />}
        {keep.error && <ErrorBox error={keep.error} />}
        {revert.error && <ErrorBox error={revert.error} />}
      </div>
    </Dialog>
  );
}

const impactTone: Record<
  Schemas["NetworkRoutingImpact"]["class"],
  "ok" | "info" | "warn" | "err"
> = {
  hitless: "ok",
  "bgp-reset-expected": "info",
  "bgp-reset": "warn",
  "ospf-adjacency": "warn",
  "ospf-clear": "warn",
  process: "err",
};

/** RoutingReview is the review's dynamic routing part (plan §9.3 step 5):
 * the summary, FRR's verdict, what each change disturbs, the secrets and
 * the guard. */
function RoutingReview({
  r,
  model,
}: {
  r: Schemas["NetworkRoutingPreview"];
  model: Model;
}) {
  const [delta, setDelta] = useState(false);
  const lines = r.delta.add.length + r.delta.delete.length;
  return (
    <div className="space-y-3 rounded-md border border-line p-3">
      <div className="flex flex-wrap items-center gap-2">
        <p className="text-sm font-medium">Dynamic routing</p>
        {r.enabled ? (
          <>
            <Badge tone={!r.checked ? "neutral" : r.syntax_ok ? "ok" : "err"}>
              {!r.checked ? "not checked" : r.syntax_ok ? "FRR accepts the configuration" : "FRR rejects it"}
            </Badge>
            {r.restart && <Badge tone="err">FRR restarts</Badge>}
            {r.router_id && (
              <span className="text-[12.5px] text-fg-muted">
                router ID <span className="mono">{r.router_id}</span>
              </span>
            )}
          </>
        ) : (
          <Badge tone="warn">turns FRR off</Badge>
        )}
      </div>
      <p className="text-[13px] text-fg-muted">{routingSummary(model.routing)}</p>
      {r.impact.length > 0 && (
        <ul className="space-y-1.5">
          {r.impact.map((x, i) => (
            <li key={i} className="flex items-start gap-2 text-[13px]">
              <Badge tone={impactTone[x.class]}>{x.class}</Badge>
              <span>
                <span className="mono">{x.target}</span>: {x.text}
              </span>
            </li>
          ))}
        </ul>
      )}
      {r.delta_computed && lines > 0 && (
        <div>
          <button
            type="button"
            className="text-[12.5px] text-accent hover:underline"
            onClick={() => setDelta(!delta)}
          >
            {delta ? "Hide" : "Show"} FRR's change ({lines} line{lines === 1 ? "" : "s"}, secrets masked)
          </button>
          {delta && (
            <pre className="mono mt-1.5 max-h-56 overflow-auto rounded-md border border-line bg-surface-2 p-2 text-[12px]">
              {r.delta.delete.map((l) => `- ${l}`).join("\n")}
              {r.delta.delete.length > 0 && r.delta.add.length > 0 ? "\n" : ""}
              {r.delta.add.map((l) => `+ ${l}`).join("\n")}
            </pre>
          )}
        </div>
      )}
      {r.enabled && !r.delta_computed && r.checked && (
        <p className="text-[12.5px] text-fg-muted">FRR is not running: it starts with this configuration.</p>
      )}
      {r.secrets.length > 0 && (
        <ul className="flex flex-wrap gap-2 text-[12.5px]">
          {r.secrets.map((x) => (
            <li key={x.name}>
              <Badge tone={x.state === "missing" ? "err" : x.state === "new" ? "warn" : "ok"}>
                {x.what}: {x.state === "new" ? "new value" : x.state}
              </Badge>
            </li>
          ))}
        </ul>
      )}
      {r.guard.length > 0 && (
        <details className="text-[12.5px]">
          <summary className="cursor-pointer text-fg-muted">
            Never accepted from neighbors (the guard, {r.guard.length})
          </summary>
          <ul className="mt-1 list-disc pl-5 text-fg-muted">
            {r.guard.map((g) => (
              <li key={g}>{g}</li>
            ))}
          </ul>
        </details>
      )}
    </div>
  );
}

/** PendingRouting follows the neighbors while a routing change waits for
 * confirmation: keep it once they are up. */
function PendingRouting({ tx }: { tx: Tx }) {
  const q = useRoutingStatus(tx.routing !== "stopped", true);
  const s = q.data;
  const ns = [
    ...(s?.ospf?.neighbors ?? []).map((n) => ({
      key: "ospf" + n.address,
      label: `OSPF ${n.address}`,
      state: n.state,
      up: n.up_ms,
    })),
    ...(s?.bgp?.neighbors ?? []).map((n) => ({
      key: "bgp" + n.address,
      label: `BGP ${n.address}${n.description ? ` (${n.description})` : ""}`,
      state: n.state,
      up: n.up_ms,
    })),
  ];
  return (
    <div className="space-y-2 rounded-md border border-line p-3">
      <p className="flex items-center gap-2 text-[13px] font-medium">
        Dynamic routing: FRR {tx.routing}
        {tx.job_id ? (
          <RouterLink
            to="/jobs/$id"
            params={{ id: String(tx.job_id) }}
            className="ml-auto text-[12.5px] font-normal text-accent hover:underline"
          >
            Job log
          </RouterLink>
        ) : null}
      </p>
      {tx.routing === "stopped" ? (
        <p className="text-[12.5px] text-fg-muted">FRR is stopped; its routes are withdrawn.</p>
      ) : (
        <>
          {q.isLoading && <Spinner />}
          {s && ns.length === 0 && (
            <p className="text-[12.5px] text-fg-muted">No neighbors yet. They usually come up within seconds to a minute.</p>
          )}
          <div className="flex flex-wrap gap-2">
            {ns.map((n) => (
              <span
                key={n.key}
                className="inline-flex items-center gap-1.5 rounded border border-line px-2 py-0.5 text-[12.5px]"
              >
                <Dot tone={routingTone(n.state) === "ok" ? "ok" : routingTone(n.state) === "err" ? "err" : "warn"} />
                <span className="mono">{n.label}</span>
                <span className="text-fg-muted">
                  {n.state}
                  {n.up ? ` · ${fmtUptime(n.up)}` : ""}
                </span>
              </span>
            ))}
          </div>
        </>
      )}
      {(tx.routing_residual ?? []).length > 0 && (
        <Callout tone="warn" title="FRR didn't take some Advanced lines as written">
          <ul className="mono list-disc pl-5 text-[12px]">
            {tx.routing_residual!.map((l) => (
              <li key={l}>{l}</li>
            ))}
          </ul>
        </Callout>
      )}
    </div>
  );
}

// ----- Firewall -----

type FW = NonNullable<Model["firewall"]>;
type FWRule = FW["rules"][number];

const reachTone = {
  anywhere: "warn",
  restricted: "ok",
  blocked: "neutral",
  local: "neutral",
} as const;
const fromLabel: Record<string, string> = {
  mgmt: "management sources",
  ue: "UE pools",
  core: "core peers",
  any: "anywhere",
};

function newFirewall(): FW {
  return {
    mode: "appliance",
    mgmt_sources: [],
    ue_pools: [],
    core_peers: [],
    ssh_port: 22,
    allow_ping: true,
    log_drops: false,
    rules: [],
  };
}

function FirewallTab({
  model,
  st,
  writable,
  onChange,
}: {
  model: Model;
  st: State;
  writable: boolean;
  onChange: (fn: (m: Model) => void) => void;
}) {
  const [ruleEdit, setRuleEdit] = useState<{
    rule: FWRule;
    index: number;
  } | null>(null);
  const [showRules, setShowRules] = useState(false);
  const fw = model.firewall;
  const set = (fn: (f: FW) => void) =>
    onChange((m) => {
      if (m.firewall) fn(m.firewall);
    });
  const setEmpty = (from: string) => {
    if (!fw) return true;
    const l =
      from === "mgmt"
        ? fw.mgmt_sources
        : from === "ue"
          ? fw.ue_pools
          : from === "core"
            ? [...fw.core_peers, ...st.auto_core_peers]
            : [];
    return l.length === 0;
  };

  return (
    <div className="space-y-4">
      {st.other_firewalls.length > 0 && (
        <Callout tone="warn" title="Other firewall tools are active">
          {st.other_firewalls.join(", ")}. Packets must pass every firewall, so
          disable them to make EasyIMS's rules the only ones.
        </Callout>
      )}
      {!fw ? (
        <Card>
          <CardHeader
            title="EasyIMS doesn't manage the firewall"
            description={
              st.firewall_active
                ? "An EasyIMS ruleset is loaded, but it isn't part of the saved settings."
                : "This host has no EasyIMS firewall rules. Every port that a program listens on can be reached from any network this host is on."
            }
            actions={
              writable && (
                <Button
                  variant="primary"
                  onClick={() =>
                    onChange((m) => void (m.firewall = newFirewall()))
                  }
                >
                  Manage the firewall
                </Button>
              )
            }
          />
        </Card>
      ) : (
        <>
          <Card>
            <CardHeader
              title="Mode"
              description={
                <>
                  Rules live in their own nftables table (
                  <span className="mono">inet easyims</span>) and never touch
                  other software's rules.{" "}
                  {st.firewall_active ? (
                    <Badge tone="ok">loaded</Badge>
                  ) : (
                    <Badge>not loaded</Badge>
                  )}
                </>
              }
            />
            <div className="space-y-3 p-4">
              <Segmented
                value={fw.mode}
                onChange={(v) => set((f) => void (f.mode = v))}
                options={[
                  { value: "appliance", label: "Appliance" },
                  { value: "scoped", label: "Scoped" },
                  { value: "off", label: "Off" },
                ]}
              />
              <p className="text-[13px] text-fg-muted">
                {
                  {
                    appliance:
                      "Everything is dropped unless a rule below allows it. Recommended for a dedicated IMS host.",
                    scoped:
                      "Only EasyIMS's own ports are restricted to the sources below; other ports are left as they are.",
                    off: "EasyIMS loads no rules.",
                  }[fw.mode]
                }
              </p>
              <div className="flex flex-wrap items-end gap-6">
                <Field label="SSH port" hint="0 blocks SSH">
                  <Input
                    type="number"
                    className="w-28"
                    value={fw.ssh_port}
                    onChange={(e) =>
                      set(
                        (f) =>
                          void (f.ssh_port = parseInt(e.target.value, 10) || 0),
                      )
                    }
                  />
                </Field>
                <Switch
                  checked={fw.allow_ping}
                  onCheckedChange={(v) => set((f) => void (f.allow_ping = v))}
                  label="Answer ping"
                />
                <Switch
                  checked={fw.log_drops}
                  onCheckedChange={(v) => set((f) => void (f.log_drops = v))}
                  label="Log dropped packets"
                />
              </div>
            </div>
          </Card>

          <Card>
            <CardHeader
              title="Address sets"
              description="Who may reach each kind of service. An empty set means anywhere."
            />
            <div className="grid gap-4 p-4 md:grid-cols-3">
              <ListField
                label="Management sources"
                hint="Web UI and SSH, e.g. 192.0.2.0/24"
                value={fw.mgmt_sources}
                onChange={(v) => set((f) => void (f.mgmt_sources = v))}
                placeholder="anywhere"
              />
              <div>
                <ListField
                  label="UE pools"
                  hint="Phones' addresses: SIP, IPsec and media, e.g. 10.45.0.0/16"
                  value={fw.ue_pools}
                  onChange={(v) => set((f) => void (f.ue_pools = v))}
                  placeholder="anywhere"
                />
                {(() => {
                  const routed = model.routes
                    .filter((r) => r.purpose === "ue_pool")
                    .map((r) => r.destination)
                    .filter((d) => !fw.ue_pools.includes(d));
                  return (
                    writable &&
                    routed.length > 0 && (
                      <button
                        type="button"
                        className="mt-1 text-xs text-accent hover:underline"
                        onClick={() =>
                          set(
                            (f) =>
                              void (f.ue_pools = [...f.ue_pools, ...routed]),
                          )
                        }
                      >
                        Use the UE pool routes ({routed.join(", ")})
                      </button>
                    )
                  );
                })()}
              </div>
              <div>
                <ListField
                  label="Core peers"
                  hint="PCRF, SCP/PCF and other packet-core hosts"
                  value={fw.core_peers}
                  onChange={(v) => set((f) => void (f.core_peers = v))}
                  placeholder="anywhere"
                />
                {st.auto_core_peers.length > 0 && (
                  <p className="mt-1 text-xs text-fg-subtle">
                    Added from IMS setup:{" "}
                    <span className="mono">
                      {st.auto_core_peers.join(", ")}
                    </span>
                  </p>
                )}
              </div>
            </div>
          </Card>

          <Card>
            <CardHeader
              title="Service rules"
              description="Generated from what EasyIMS runs. They change when the services do."
            />
            <Table>
              <thead>
                <tr>
                  <Th>Service</Th>
                  <Th>Protocol</Th>
                  <Th>Ports</Th>
                  <Th>Address</Th>
                  <Th>Allowed from</Th>
                </tr>
              </thead>
              <tbody>
                {st.service_rules.map((r, i) => (
                  <tr key={i}>
                    <Td className="text-[13px]">{r.service}</Td>
                    <Td className="mono text-[12.5px]">{r.proto}</Td>
                    <Td className="mono text-[12.5px]">{r.ports || "—"}</Td>
                    <Td className="mono text-[12.5px]">{r.address || "any"}</Td>
                    <Td className="text-[13px]">
                      {fromLabel[r.from] ?? r.from}
                      {r.from !== "any" && setEmpty(r.from) && (
                        <span className="ml-1 text-warn">
                          (empty: anywhere)
                        </span>
                      )}
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </Card>

          <Card>
            <CardHeader
              title="Custom rules"
              description="Checked after the service rules, in this order."
              actions={
                writable && (
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() =>
                      setRuleEdit({
                        rule: { action: "accept", protocol: "tcp", ports: "" },
                        index: -1,
                      })
                    }
                  >
                    <Plus className="size-4" /> Add rule
                  </Button>
                )
              }
            />
            <Table>
              <thead>
                <tr>
                  <Th>Action</Th>
                  <Th>Protocol</Th>
                  <Th>Ports</Th>
                  <Th>From</Th>
                  <Th>Interface</Th>
                  <Th>Description</Th>
                  <Th />
                </tr>
              </thead>
              <tbody>
                {fw.rules.map((r, i) => (
                  <tr key={i}>
                    <Td>
                      <Badge tone={r.action === "accept" ? "ok" : "err"}>
                        {r.action}
                      </Badge>
                    </Td>
                    <Td className="mono text-[12.5px]">{r.protocol}</Td>
                    <Td className="mono text-[12.5px]">{r.ports || "all"}</Td>
                    <Td className="mono text-[12.5px]">
                      {(r.sources ?? []).join(", ") || "anywhere"}
                    </Td>
                    <Td className="mono text-[12.5px]">
                      {r.interface || "any"}
                    </Td>
                    <Td className="text-[13px] text-fg-muted">
                      {r.description}
                    </Td>
                    <Td className="w-24 text-right whitespace-nowrap">
                      {writable && (
                        <>
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() =>
                              setRuleEdit({ rule: clone(r), index: i })
                            }
                          >
                            Edit
                          </Button>
                          <Button
                            variant="ghost"
                            size="sm"
                            aria-label="Delete rule"
                            onClick={() =>
                              set((f) => void f.rules.splice(i, 1))
                            }
                          >
                            <Trash2 className="size-4" />
                          </Button>
                        </>
                      )}
                    </Td>
                  </tr>
                ))}
                {fw.rules.length === 0 && (
                  <tr>
                    <Td colSpan={7} className="text-fg-muted">
                      No custom rules.
                    </Td>
                  </tr>
                )}
              </tbody>
            </Table>
          </Card>
        </>
      )}

      <Card>
        <CardHeader
          title="Exposure"
          description="Every port a program listens on, and who can reach it under the settings in force."
        />
        <Table>
          <thead>
            <tr>
              <Th>Program</Th>
              <Th>Listening on</Th>
              <Th>Service</Th>
              <Th>Reachable</Th>
            </tr>
          </thead>
          <tbody>
            {st.exposure.map((e, i) => (
              <tr key={i}>
                <Td className="mono text-[12.5px]">{e.process || "?"}</Td>
                <Td className="mono text-[12.5px]">
                  {e.proto}{" "}
                  {e.address.includes(":") ? `[${e.address}]` : e.address}:
                  {e.port}
                  {e.port_end ? `-${e.port_end}` : ""}
                </Td>
                <Td className="text-[13px]">{e.service || "—"}</Td>
                <Td className="text-[13px]">
                  <Badge tone={reachTone[e.reach]}>{e.reach}</Badge>
                  <span className="ml-2 text-xs text-fg-muted">{e.detail}</span>
                </Td>
              </tr>
            ))}
          </tbody>
        </Table>
      </Card>

      {st.ruleset && (
        <Card>
          <CardHeader
            title="Ruleset in force"
            actions={
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setShowRules(!showRules)}
              >
                {showRules ? "Hide" : "Show"}
              </Button>
            }
          />
          {showRules && (
            <pre className="mono overflow-x-auto border-t border-line p-4 text-[12px] leading-relaxed">
              {st.ruleset}
            </pre>
          )}
        </Card>
      )}

      {ruleEdit && (
        <RuleDialog
          initial={ruleEdit.rule}
          model={model}
          onClose={() => setRuleEdit(null)}
          onSave={(r) =>
            set((f) => {
              if (ruleEdit.index >= 0) f.rules[ruleEdit.index] = r;
              else f.rules.push(r);
            })
          }
        />
      )}
    </div>
  );
}

function RuleDialog({
  initial,
  model,
  onClose,
  onSave,
}: {
  initial: FWRule;
  model: Model;
  onClose: () => void;
  onSave: (r: FWRule) => void;
}) {
  const [r, setR] = useState<FWRule>(initial);
  const set = (fn: (x: FWRule) => void) =>
    setR((cur) => {
      const n = clone(cur);
      fn(n);
      return n;
    });
  const portProto = ["tcp", "udp", "tcp+udp", "sctp"].includes(r.protocol);
  return (
    <Dialog
      open
      onOpenChange={(v) => !v && onClose()}
      title={
        initial.description
          ? `Edit rule: ${initial.description}`
          : "Firewall rule"
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            onClick={() => {
              onSave(r);
              onClose();
            }}
          >
            Save
          </Button>
        </>
      }
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Action">
          <Segmented
            value={r.action}
            onChange={(v) => set((x) => void (x.action = v))}
            options={[
              { value: "accept", label: "Allow" },
              { value: "drop", label: "Drop" },
            ]}
          />
        </Field>
        <Field label="Protocol">
          <Select
            value={r.protocol}
            onChange={(e) =>
              set((x) => {
                x.protocol = e.target.value as FWRule["protocol"];
                if (!["tcp", "udp", "tcp+udp", "sctp"].includes(x.protocol))
                  x.ports = "";
              })
            }
          >
            {["tcp", "udp", "tcp+udp", "sctp", "icmp", "any"].map((p) => (
              <option key={p}>{p}</option>
            ))}
          </Select>
        </Field>
        <Field label="Ports" hint="e.g. 161, 8000-8100, 80,443; empty for all">
          <Input
            className="mono"
            disabled={!portProto}
            value={r.ports ?? ""}
            onChange={(e) => set((x) => void (x.ports = e.target.value.trim()))}
          />
        </Field>
        <Field label="Incoming interface">
          <Select
            value={r.interface ?? ""}
            onChange={(e) => set((x) => void (x.interface = e.target.value))}
          >
            <option value="">any</option>
            {model.interfaces.map((f) => (
              <option key={f.name}>{f.name}</option>
            ))}
          </Select>
        </Field>
        <ListField
          label="From"
          hint="Addresses or CIDRs, or @mgmt, @ue, @core; empty for anywhere"
          value={r.sources ?? []}
          onChange={(v) => set((x) => void (x.sources = v))}
          placeholder="anywhere"
        />
        <Field label="Description">
          <Input
            value={r.description ?? ""}
            onChange={(e) => set((x) => void (x.description = e.target.value))}
          />
        </Field>
      </div>
    </Dialog>
  );
}
