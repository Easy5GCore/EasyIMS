import { useMemo, useRef, useState } from "react";
import { ArrowLeft, ArrowRight, ClipboardCheck, Download, LogOut, Megaphone, Route as RouteIcon, Waypoints } from "lucide-react";
import type { Schemas } from "@/lib/api";
import { cn } from "@/lib/utils";
import { advertiseOptions, isEBGP, masked, newRouting, overlaps, prefix4, summary } from "@/lib/routing";
import { Badge, Button, Callout, Card, CardHeader, Field, Input, Switch } from "@/components/ui";
import {
  ImportFields,
  type Model,
  NeighborFields,
  NumField,
  OSPFLinkFields,
  type Routing,
  TransitFields,
  ViaChips,
  newNeighbor,
  newOSPFLink,
  useSuggestion,
} from "./fields";

type State = Schemas["NetworkState"];

// The Dynamic routing setup wizard (plan §9.3): four steps and a review.
// It builds the routing section of the page's network draft; nothing is
// applied until the standard review and confirm-or-rollback.

const steps = [
  { key: "transit", title: "Transit link", icon: Waypoints },
  { key: "routing", title: "Routing", icon: RouteIcon },
  { key: "advertise", title: "Advertise", icon: Megaphone },
  { key: "learn", title: "Learn", icon: Download },
  { key: "review", title: "Review and apply", icon: ClipboardCheck },
] as const;
type Step = (typeof steps)[number]["key"];

function Intro({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div className="rounded-lg border border-line bg-surface px-4 py-3.5">
      <h2 className="text-[15px] font-semibold text-fg">{title}</h2>
      <div className="mt-1 space-y-1.5 text-[13px] text-fg-muted">{children}</div>
    </div>
  );
}

export function RoutingWizard({
  model,
  st,
  onFinish,
  onExit,
}: {
  model: Model;
  st: State;
  /** onFinish puts the routing section into the draft and opens the review. */
  onFinish: (r: Routing) => void;
  onExit: () => void;
}) {
  const all = useSuggestion("");
  const [step, setStep] = useState<Step>("transit");
  const [r, setR] = useState<Routing>(() => newRouting(""));
  const set = (fn: (x: Routing) => void) =>
    setR((cur) => {
      const n = JSON.parse(JSON.stringify(cur)) as Routing;
      fn(n);
      return n;
    });
  const [useOSPF, setUseOSPF] = useState(true);
  const [useBGP, setUseBGP] = useState(false);
  const transit = r.transits[0]?.interface ?? "";
  const sg = useSuggestion(transit);
  const routerID = r.router_id || all.data?.router_id || sg.data?.router_id || "";

  // Advertise: ticked prefixes with their protocols.
  const options = useMemo(() => advertiseOptions(model, st.bindings, transit ? [transit] : []), [model, st.bindings, transit]);
  const [picked, setPicked] = useState<Record<string, string[]> | null>(null);
  const protos = [useOSPF ? "ospf" : "", useBGP ? "bgp" : ""].filter(Boolean);
  const ticks = picked ?? Object.fromEntries(options.filter((o) => o.suggested).map((o) => [o.prefix, protos]));
  const [custom, setCustom] = useState<{ prefix: string; via: string[]; anchor: boolean }[]>([]);

  const pools = [...new Set([...model.routes.filter((x) => x.purpose === "ue_pool").map((x) => x.destination), ...(model.firewall?.ue_pools ?? [])])];

  /** build is the routing section the wizard ends with. */
  const build = (): Routing => {
    const out: Routing = JSON.parse(JSON.stringify(r));
    out.router_id = r.router_id;
    out.ospf = useOSPF ? { graceful_restart: false, ipv6: false } : undefined;
    if (!useOSPF) for (const t of out.transits) t.ospf = undefined;
    if (!useBGP) out.bgp = undefined;
    out.advertise = [
      ...options
        .filter((o) => !o.disabled && ticks[o.prefix]?.length)
        .map((o) => ({
          prefix: o.prefix,
          kind: o.kind,
          interface: o.interface,
          via: ticks[o.prefix].filter((v) => protos.includes(v)),
          anchor: false,
          description: o.usedBy.join(", ") || undefined,
        })),
      ...custom
        .filter((c) => prefix4(c.prefix))
        .map((c) => ({ prefix: c.prefix, kind: "custom" as const, via: c.via.filter((v) => protos.includes(v)), anchor: c.anchor })),
    ].filter((a) => a.via.length > 0);
    return out;
  };

  const problems: Partial<Record<Step, string[]>> = {};
  const add = (s: Step, p: string) => (problems[s] ??= []).push(p);
  if (!transit) add("transit", "Choose a transit interface.");
  if (!useOSPF && !useBGP) add("routing", "Turn on OSPF, BGP or both.");
  const link = r.transits[0]?.ospf;
  if (useOSPF && link && link.auth !== "none" && !link.key) add("routing", "Enter or generate the OSPF key.");
  if (useBGP) {
    if (!(r.bgp?.asn ?? 0)) add("routing", "Enter this host's AS number.");
    for (const n of r.bgp?.neighbors ?? []) {
      if (!n.address || !n.remote_asn) add("routing", "Each neighbor needs an address and a remote AS.");
      if (n.auth === "md5" && !n.password) add("routing", `Enter the password for ${n.address || "the neighbor"}.`);
    }
  }
  for (const c of custom) {
    if (!prefix4(c.prefix)) add("advertise", `${c.prefix || "A custom prefix"} is not an IPv4 prefix in CIDR form.`);
    else if (masked(c.prefix) !== c.prefix) add("advertise", `${c.prefix} has host bits set; did you mean ${masked(c.prefix)}?`);
  }
  if (r.import.preset === "custom" && !r.import.accept.length) add("learn", "List at least one prefix to accept, or pick another option.");
  const blocking = Object.values(problems).flat();

  const idx = steps.findIndex((s) => s.key === step);
  // The link type follows the transit's prefix (/30, /31: point-to-point)
  // once, when leaving the first step; later the field is the user's.
  const typed = useRef(false);
  const go = (s: Step) => {
    if (step === "transit" && s !== "transit" && !typed.current && sg.data && r.transits[0]?.ospf) {
      typed.current = true;
      const network = sg.data.network;
      set((x) => void (x.transits[0].ospf!.network = network));
    }
    setStep(s);
    document.getElementById("main")?.scrollTo({ top: 0 });
  };

  return (
    <div className="grid gap-5 lg:grid-cols-[220px_1fr]">
      <nav className="space-y-0.5" aria-label="Dynamic routing setup steps">
        <p className="label-caps px-3 pb-1.5">Set up dynamic routing</p>
        {steps.map((s, i) => {
          const Icon = s.icon;
          return (
            <button
              key={s.key}
              type="button"
              onClick={() => go(s.key)}
              className={cn(
                "flex w-full items-center gap-2.5 rounded-md px-3 py-2 text-left text-[13px] transition-colors",
                step === s.key ? "bg-surface-3 font-medium text-fg" : "text-fg-muted hover:bg-surface-2 hover:text-fg",
              )}
            >
              <span
                className={cn(
                  "grid size-5 shrink-0 place-items-center rounded-full border text-[11px]",
                  step === s.key ? "border-accent text-accent" : "border-line-strong",
                )}
              >
                {i + 1}
              </span>
              <Icon className="size-3.5 shrink-0" />
              <span className="flex-1">{s.title}</span>
              {problems[s.key] && s.key !== step && <span className="size-2 rounded-full bg-warn" aria-label="needs attention" />}
            </button>
          );
        })}
        <div className="pt-3">
          <Button variant="ghost" size="sm" onClick={onExit}>
            <LogOut className="size-3.5" /> Exit wizard
          </Button>
        </div>
      </nav>

      <div className="min-w-0 space-y-4">
        {step === "transit" && (
          <>
            <Intro title="The transit link">
              <p>
                The interface that faces your router. EasyIMS announces its service addresses over it and learns routes (to the
                packet core's UE pools, a default route) from it. The host stays a host: it never forwards traffic for others.
              </p>
              <p>A second transit can be added later from the tab.</p>
            </Intro>
            <Card className="p-4">
              <TransitFields
                iface={transit}
                taken={[]}
                model={model}
                onChange={(iface) =>
                  set((x) => {
                    x.transits = iface ? [{ interface: iface, ospf: x.transits[0]?.ospf ?? (useOSPF ? newOSPFLink() : undefined) }] : [];
                  })
                }
              />
            </Card>
          </>
        )}

        {step === "routing" && (
          <>
            <Intro title="Routing protocols">
              <p>
                OSPF suits a router in your own network (one area, automatic neighbors). BGP suits a provider edge or a core
                router that expects sessions. Both can run together.
              </p>
            </Intro>
            <Card className="p-4">
              <Field label="Router ID" hint="An IPv4 address naming this router; empty picks one (a service address first)">
                <Input className="mono" value={r.router_id} placeholder={routerID} onChange={(e) => set((x) => void (x.router_id = e.target.value.trim()))} />
              </Field>
            </Card>
            <Card>
              <CardHeader
                title={
                  <label className="flex items-center gap-2">
                    <Switch
                      checked={useOSPF}
                      onCheckedChange={(v) => {
                        setUseOSPF(v);
                        if (v && transit && !r.transits[0]?.ospf)
                          set((x) => void (x.transits[0].ospf = newOSPFLink(sg.data?.network ?? "point-to-point")));
                      }}
                      label="OSPF"
                    />
                    OSPF
                  </label>
                }
                description={transit ? `On ${transit}` : "Choose the transit first"}
              />
              {useOSPF && transit && (
                <div className="p-4">
                  {!r.transits[0]?.ospf ? (
                    <Button variant="outline" onClick={() => set((x) => void (x.transits[0].ospf = newOSPFLink(sg.data?.network ?? "point-to-point")))}>
                      Configure OSPF on {transit}
                    </Button>
                  ) : (
                    <OSPFLinkFields l={r.transits[0].ospf!} iface={transit} set={(fn) => set((x) => fn(x.transits[0].ospf!))} />
                  )}
                </div>
              )}
            </Card>
            <Card>
              <CardHeader
                title={
                  <label className="flex items-center gap-2">
                    <Switch
                      checked={useBGP}
                      onCheckedChange={(v) => {
                        setUseBGP(v);
                        if (v && !r.bgp) set((x) => void (x.bgp = { asn: 0, graceful_restart: "helper", neighbors: [newNeighbor(sg.data?.neighbor ?? "")] }));
                      }}
                      label="BGP"
                    />
                    BGP
                  </label>
                }
                description="Sessions to one or more neighbors"
              />
              {useBGP && r.bgp && (
                <div className="space-y-5 p-4">
                  <NumField
                    label="Local AS"
                    hint="This host's AS number (private: 64512–65534 or 4200000000–4294967294)"
                    value={r.bgp.asn}
                    max={4294967295}
                    onChange={(v) => set((x) => void (x.bgp!.asn = v))}
                  />
                  {r.bgp.neighbors.map((n, i) => (
                    <div key={i} className="space-y-3 rounded-md border border-line p-3">
                      <div className="flex items-center gap-2">
                        <p className="text-[13px] font-medium">Neighbor {i + 1}</p>
                        {n.remote_asn > 0 && r.bgp!.asn > 0 && <Badge tone={isEBGP(r.bgp!.asn, n.remote_asn) ? "info" : "warn"}>{isEBGP(r.bgp!.asn, n.remote_asn) ? "eBGP" : "iBGP"}</Badge>}
                        {r.bgp!.neighbors.length > 1 && (
                          <Button size="sm" variant="ghost" className="ml-auto" onClick={() => set((x) => void x.bgp!.neighbors.splice(i, 1))}>
                            Remove
                          </Button>
                        )}
                      </div>
                      <NeighborFields
                        n={n}
                        set={(fn) => set((x) => fn(x.bgp!.neighbors[i]))}
                        localAS={r.bgp!.asn}
                        interfaces={model.interfaces.map((f) => f.name)}
                      />
                    </div>
                  ))}
                  <Button variant="outline" size="sm" onClick={() => set((x) => void x.bgp!.neighbors.push(newNeighbor()))}>
                    Add another neighbor
                  </Button>
                </div>
              )}
            </Card>
          </>
        )}

        {step === "advertise" && (
          <>
            <Intro title="What to announce">
              <p>
                Tick the addresses the network should reach this host's services on. Service addresses used by IMS services
                reachable from outside are ticked already.
              </p>
            </Intro>
            {!protos.length && <Callout tone="warn">Turn on OSPF or BGP first (step 2).</Callout>}
            {(["service", "subnet"] as const).map((g) => {
              const list = options.filter((o) => o.group === g);
              if (!list.length) return null;
              return (
                <Card key={g}>
                  <CardHeader title={g === "service" ? "Service addresses" : "Interface subnets"} />
                  <ul>
                    {list.map((o) => {
                      const via = ticks[o.prefix] ?? [];
                      return (
                        <li key={o.prefix} className={cn("flex flex-wrap items-center gap-3 border-b border-line px-4 py-2 last:border-b-0", o.disabled && "opacity-60")}>
                          <input
                            type="checkbox"
                            aria-label={`Announce ${o.prefix}`}
                            disabled={!!o.disabled}
                            checked={via.length > 0}
                            onChange={(e) => setPicked({ ...ticks, [o.prefix]: e.target.checked ? protos : [] })}
                          />
                          <span className="mono">{o.prefix}</span>
                          <span className="text-[12.5px] text-fg-muted">
                            on {o.interface}
                            {o.usedBy.length > 0 && ` · ${o.usedBy.join(", ")}`}
                          </span>
                          {o.disabled ? (
                            <span className="ml-auto text-[12.5px] text-fg-muted">{o.disabled}</span>
                          ) : (
                            <span className="ml-auto">
                              <ViaChips via={via} ospf={useOSPF} bgp={useBGP} onChange={(v) => setPicked({ ...ticks, [o.prefix]: v })} />
                            </span>
                          )}
                        </li>
                      );
                    })}
                  </ul>
                </Card>
              );
            })}
            <Card>
              <CardHeader
                title="Custom prefixes"
                description="Announced as typed. Anchored with a discard route by default, so BGP keeps announcing it."
                actions={
                  <Button size="sm" variant="outline" onClick={() => setCustom([...custom, { prefix: "", via: protos, anchor: true }])}>
                    Add a prefix
                  </Button>
                }
              />
              {custom.length === 0 ? (
                <p className="px-4 py-3 text-[12.5px] text-fg-muted">None.</p>
              ) : (
                <ul>
                  {custom.map((c, i) => {
                    const mgmt = !!prefix4(c.prefix) && (model.firewall?.mgmt_sources ?? []).some((m) => overlaps(m, c.prefix));
                    const upd = (fn: (x: (typeof custom)[number]) => void) => {
                      const n = custom.map((x) => ({ ...x }));
                      fn(n[i]);
                      setCustom(n);
                    };
                    return (
                      <li key={i} className="flex flex-wrap items-center gap-3 border-b border-line px-4 py-2 last:border-b-0">
                        <Input className="mono w-48" value={c.prefix} placeholder="192.0.2.0/24" onChange={(e) => upd((x) => void (x.prefix = e.target.value.trim()))} />
                        <ViaChips via={c.via} ospf={useOSPF} bgp={useBGP} onChange={(v) => upd((x) => void (x.via = v))} />
                        <label className="flex items-center gap-2 text-[12.5px]">
                          <Switch checked={c.anchor} onCheckedChange={(v) => upd((x) => void (x.anchor = v))} label="Anchor" /> Anchor
                        </label>
                        {mgmt && <Badge tone="warn">covers the management network</Badge>}
                        <Button size="sm" variant="ghost" className="ml-auto" onClick={() => setCustom(custom.filter((_, j) => j !== i))}>
                          Remove
                        </Button>
                      </li>
                    );
                  })}
                </ul>
              )}
            </Card>
          </>
        )}

        {step === "learn" && (
          <>
            <Intro title="What to learn">
              <p>
                Which routes from the neighbors this host may use. Whatever you pick, the guard keeps the path to the
                management network and this host's own subnets out of reach of learned routes.
              </p>
            </Intro>
            <Card className="p-4">
              <ImportFields
                p={r.import}
                set={(fn) => set((x) => fn(x.import))}
                guard={[]}
                pools={pools}
                hasStaticDefault={model.interfaces.some((f) => f.enabled && !!f.gateway4)}
              />
            </Card>
            {pools.length > 0 && (
              <p className="text-[12.5px] text-fg-muted">
                UE pools keep their static route to the packet core until you set them to learned in Routes, UE pool routing.
              </p>
            )}
          </>
        )}

        {step === "review" && (
          <>
            <Intro title="Review">
              <p>{summary(build())}</p>
              <p>
                Next, the standard review checks the configuration with FRR, lists what changes and what it disturbs, and asks
                you to acknowledge the warnings. After applying, keep the change once the neighbors come up; otherwise it is
                reverted at its deadline.
              </p>
            </Intro>
            {blocking.length > 0 && (
              <Callout tone="err" title="Before the review">
                <ul className="list-disc pl-5">
                  {blocking.map((p) => (
                    <li key={p}>{p}</li>
                  ))}
                </ul>
              </Callout>
            )}
          </>
        )}

        {step !== "review" && (problems[step] ?? []).length > 0 && (
          <Callout tone="warn">
            <ul className="list-disc pl-5">
              {problems[step]!.map((p) => (
                <li key={p}>{p}</li>
              ))}
            </ul>
          </Callout>
        )}

        <div className="flex items-center gap-2 pt-1">
          {idx > 0 && (
            <Button variant="ghost" onClick={() => go(steps[idx - 1].key)}>
              <ArrowLeft className="size-3.5" /> Back
            </Button>
          )}
          <span className="flex-1" />
          {step !== "review" ? (
            <Button variant="primary" onClick={() => go(steps[idx + 1].key)}>
              Next <ArrowRight className="size-3.5" />
            </Button>
          ) : (
            <Button variant="primary" disabled={blocking.length > 0} onClick={() => onFinish(build())}>
              Review and apply
            </Button>
          )}
        </div>
      </div>
    </div>
  );
}
