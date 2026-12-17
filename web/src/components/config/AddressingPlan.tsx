import { useMemo, useState } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { keepPreviousData, useMutation, useQuery } from "@tanstack/react-query";
import { Copy, Network, Wand2 } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { stageNetworkModel } from "@/lib/networkstage";
import { interfaceSubnets, subnetProblem } from "@/lib/addressing";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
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

type ApiSite = Schemas["Site"];
type Plan = Schemas["AddrPlanResult"];
type AddressOption = Schemas["AddressOption"];
type Mode = "l3" | "l2";

/**
 * Addressing: the wizard's way to give every service its address from one
 * subnet. Routed (L3) takes a subnet you reserve and hands out one /32 per
 * service; the /32s go on a dummy interface and OSPF or BGP announces them.
 * Shared subnet (L2) suggests free addresses of an interface's subnet. The
 * addresses stay editable in the cards below; the plan only fills them in.
 * Nothing is configured from here: for a routed plan the host changes (the
 * dummy interface, its /32s, the routing announcements) are derived by the
 * API and handed to the Network page's review and apply.
 */
export function AddressingPlan({
  site,
  addresses,
  canProbe,
  onApply,
}: {
  site: ApiSite;
  addresses: AddressOption[];
  canProbe: boolean;
  onApply: (s: ApiSite) => void;
}) {
  const ifaces = useMemo(() => interfaceSubnets(addresses), [addresses]);
  const [mode, setMode] = useState<Mode>("l3");
  const [subnet, setSubnet] = useState("");
  const [iface, setIface] = useState("");
  const [probe, setProbe] = useState(false);
  const [probed, setProbed] = useState<{ addrs: string[]; note?: string } | null>(null);

  const l3Problem = subnetProblem(subnet);
  const ready = mode === "l3" ? l3Problem === "" : iface !== "";
  const body = (assign: boolean, doProbe: boolean) => ({
    site,
    mode,
    assign,
    probe: doProbe,
    subnet: mode === "l3" ? subnet.trim() : undefined,
    interface: mode === "l2" ? iface : undefined,
  });

  // The check re-runs whenever an address in the site changes, so typos in
  // the cards below show up here.
  const addrKey = JSON.stringify([
    site.pcscf.ip,
    site.pcscf.core_ip,
    site.media.ip,
    site.mmtel?.ut?.ip,
    site.mms?.ip,
    site.pstn?.media_ip,
    site.pstn?.carriers?.map((c) => c.bind_ip),
    site.pstn?.enabled,
    site.rx.enabled,
    site.n5.enabled,
  ]);
  const check = useQuery({
    queryKey: ["addressing-plan", mode, subnet.trim(), iface, addrKey],
    queryFn: () =>
      unwrap(api.POST("/ims/addressing/plan", { body: body(false, false) })),
    enabled: ready,
    placeholderData: keepPreviousData,
    retry: false,
  });
  const assign = useMutation({
    mutationFn: () =>
      unwrap(api.POST("/ims/addressing/plan", { body: body(true, probe) })),
    onSuccess: (p) => {
      const { $schema: _ignored, ...rest } = p.site as ApiSite & {
        $schema?: string;
      };
      onApply(rest as ApiSite);
      setProbed(probe ? { addrs: p.probed, note: p.probe_note } : null);
    },
  });

  const plan: Plan | undefined = ready ? check.data : undefined;

  // L3: what the host needs so the /32s exist and are reachable.
  const can = useCan();
  const navigate = useNavigate();
  const l3Addrs = useMemo(
    () =>
      mode === "l3" && plan
        ? plan.assignments.map((a) => ({
            address: a.address,
            label: `${a.component} ${a.purpose}`,
          }))
        : [],
    [mode, plan],
  );
  const hostPlan = useQuery({
    queryKey: ["addressing-host-plan", JSON.stringify(l3Addrs)],
    queryFn: () =>
      unwrap(
        api.POST("/ims/addressing/host-plan", {
          body: { addresses: l3Addrs },
        }),
      ),
    enabled: l3Addrs.length > 0 && can("network.read"),
    placeholderData: keepPreviousData,
    retry: false,
  });
  const host = mode === "l3" && l3Addrs.length > 0 ? hostPlan.data : undefined;
  const stage = () => {
    if (!host) return;
    const { $schema: _ignored, ...model } = host.model as typeof host.model & {
      $schema?: string;
    };
    stageNetworkModel(model);
    void navigate({ to: "/network" });
  };
  const errors = plan?.issues.filter((i) => i.severity === "error") ?? [];
  const warnings = plan?.issues.filter((i) => i.severity === "warning") ?? [];
  const copy = (t: string) => void navigator.clipboard?.writeText(t);

  return (
    <Card>
      <CardHeader
        title="Addressing"
        description="Give every service its own address from one subnet, instead of picking each one below. Each address stays editable afterwards."
        actions={
          <Segmented<Mode>
            value={mode}
            onChange={(m) => {
              setMode(m);
              setProbed(null);
            }}
            options={[
              { value: "l3", label: "Routed (L3)" },
              { value: "l2", label: "Shared subnet (L2)" },
            ]}
          />
        }
      />
      <div className="space-y-4 p-4">
        {mode === "l3" ? (
          <p className="text-[13px] text-fg-muted">
            Every service gets a /32 from one subnet you reserve for them.
            The /32s sit on a dummy interface and OSPF or BGP announces them
            (the host changes are worked out below and applied through the
            Network page's review), so the subnet must not be a network that
            is connected to this host or one of the UE pools.
          </p>
        ) : (
          <p className="text-[13px] text-fg-muted">
            The services share the subnet of an interface this host already
            has. Free addresses are suggested; add them to the interface
            before you deploy.
          </p>
        )}
        <div className="grid items-end gap-4 sm:grid-cols-2">
          {mode === "l3" ? (
            <Field
              label="Service subnet"
              hint="For example 10.100.0.0/24. Network and broadcast addresses and addresses already in use are skipped."
              error={subnet !== "" && l3Problem ? l3Problem : undefined}
            >
              <Input
                className="mono"
                value={subnet}
                placeholder="10.100.0.0/24"
                onChange={(e) => setSubnet(e.target.value.trim())}
              />
            </Field>
          ) : (
            <Field
              label="Interface"
              hint={
                plan?.subnet
                  ? `Subnet ${plan.subnet}${plan.gateway ? `, gateway ${plan.gateway}` : ""}`
                  : "The interface whose subnet the services share"
              }
            >
              <Select value={iface} onChange={(e) => setIface(e.target.value)}>
                <option value="">Choose an interface…</option>
                {ifaces.map((i) => (
                  <option key={i.interface} value={i.interface}>
                    {i.interface} · {i.subnets.join(", ")}
                    {i.up ? "" : " (down)"}
                  </option>
                ))}
              </Select>
            </Field>
          )}
          <div className="flex flex-wrap items-center gap-3">
            {mode === "l2" && canProbe && (
              <label className="flex items-center gap-2 text-[13px] text-fg-muted">
                <Switch
                  checked={probe}
                  onCheckedChange={setProbe}
                  aria-label="Check which addresses answer on the network"
                />
                Check which addresses answer
              </label>
            )}
            <Button
              variant="primary"
              disabled={!ready || !canProbe || assign.isPending}
              loading={assign.isPending}
              onClick={() => assign.mutate()}
            >
              <Wand2 className="size-4" />
              {mode === "l3" ? "Assign addresses" : "Suggest addresses"}
            </Button>
          </div>
        </div>
        {mode === "l2" && probe && (
          <p className="text-[12px] text-fg-subtle">
            The check sends one empty UDP packet to each candidate address so
            the host resolves it with ARP, then reads what answered. It
            changes nothing.
          </p>
        )}
        <ErrorBox error={assign.error ?? (ready ? check.error : null)} />
        {probed && (
          <Callout
            tone={probed.note ? "warn" : "info"}
            title={probed.note ? "No network check" : "Network check"}
          >
            {probed.note ??
              (probed.addrs.length
                ? `Already answering, so skipped: ${probed.addrs.join(", ")}`
                : "None of the candidate addresses answered.")}
          </Callout>
        )}
        {ready && check.isFetching && !plan && <Spinner />}
        {plan && (
          <>
            {errors.length > 0 && (
              <Callout tone="err" title="Fix these">
                <ul className="list-disc pl-5">
                  {errors.map((i) => (
                    <li key={i.message}>{i.message}</li>
                  ))}
                </ul>
              </Callout>
            )}
            {warnings.length > 0 && (
              <Callout tone="warn" title="Check these">
                <ul className="list-disc pl-5">
                  {warnings.map((i) => (
                    <li key={i.message}>{i.message}</li>
                  ))}
                </ul>
              </Callout>
            )}
            {plan.assignments.length > 0 && (
              <Table>
                <thead>
                  <tr>
                    <Th>Service</Th>
                    <Th>Address</Th>
                    <Th>On this host</Th>
                  </tr>
                </thead>
                <tbody>
                  {plan.assignments.map((a) => (
                    <tr key={a.slot}>
                      <Td>
                        {a.component}
                        <span className="block text-[12px] text-fg-muted">
                          {a.purpose}
                        </span>
                      </Td>
                      <Td className="mono text-[12.5px]">
                        {a.address}/{a.prefix}
                      </Td>
                      <Td>
                        {a.on_host ? (
                          <Badge tone="ok">yes</Badge>
                        ) : (
                          <Badge tone="warn">to add</Badge>
                        )}
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
            {mode === "l3" && can("network.read") && (
              <HostChanges
                host={host}
                error={hostPlan.error}
                canStage={can("network.write")}
                onStage={stage}
              />
            )}
            {(mode === "l2" || !can("network.read")) && plan.configure.length > 0 && (
              <Callout
                tone="info"
                title={
                  mode === "l3"
                    ? "Put these /32s on a dummy interface before you deploy"
                    : "Add these addresses to the interface before you deploy"
                }
              >
                <div className="flex flex-wrap items-center gap-1.5">
                  {plan.configure.map((c) => (
                    <code
                      key={c}
                      className="mono rounded border border-line bg-surface px-1.5 py-0.5 text-[12px]"
                    >
                      {c}
                    </code>
                  ))}
                  <Button
                    variant="ghost"
                    size="sm"
                    aria-label="Copy the addresses"
                    onClick={() => copy(plan.configure.join("\n"))}
                  >
                    <Copy className="size-3.5" />
                  </Button>
                </div>
                <p className="mt-1.5 text-[12.5px]">
                  Add them on the{" "}
                  <Link
                    to="/network"
                    className="text-accent underline"
                  >
                    Network page
                  </Link>
                  {mode === "l3"
                    ? ", then announce them under Dynamic routing so the router learns them."
                    : "."}
                </p>
              </Callout>
            )}
            {mode === "l2" && plan.free.length > 0 && (
              <p className="text-[12.5px] text-fg-muted">
                Next free addresses:{" "}
                <span className="mono">{plan.free.slice(0, 8).join(", ")}</span>
              </p>
            )}
            {plan.ue_pools.length > 0 && (
              <p className="text-[12px] text-fg-subtle">
                Checked against the UE pools: {plan.ue_pools.join(", ")}.
              </p>
            )}
          </>
        )}
        {!canProbe && (
          <p className="text-[12.5px] text-fg-muted">
            Read-only: assigning addresses needs the config.write permission.
          </p>
        )}
      </div>
    </Card>
  );
}

type HostPlan = Schemas["NetworkHostPlan"];

/**
 * HostChanges shows exactly what the routed plan adds to the host's network
 * (interface, addresses, announcements) and hands it to the Network page,
 * where it is validated, applied and reverted automatically unless
 * confirmed. Nothing here changes the host.
 */
function HostChanges({
  host,
  error,
  canStage,
  onStage,
}: {
  host?: HostPlan;
  error: unknown;
  canStage: boolean;
  onStage: () => void;
}) {
  if (error) return <ErrorBox error={error} />;
  if (!host) return <Spinner />;
  const newAddrs = host.addresses.filter((a) => a.new);
  const newAnn = host.announce.filter((a) => a.new || a.added.length > 0);
  return (
    <Callout
      tone={host.problems.length ? "err" : host.changed ? "info" : "ok"}
      title={
        host.changed
          ? "Network changes this plan needs on the host"
          : "The host's network already has everything this plan needs"
      }
    >
      {host.changed && (
        <ul className="list-disc space-y-0.5 pl-5 text-[13px]">
          {host.new_interface && (
            <li>
              Create the dummy interface{" "}
              <code className="mono">{host.interface}</code>
            </li>
          )}
          {newAddrs.length > 0 && (
            <li>
              Put {newAddrs.length === 1 ? "this address" : "these addresses"}{" "}
              on <code className="mono">{host.interface}</code>:{" "}
              <span className="mono">
                {newAddrs.map((a) => a.address).join(", ")}
              </span>
            </li>
          )}
          {newAnn.map((a) => (
            <li key={a.prefix}>
              {a.new ? "Announce" : "Also announce"}{" "}
              <code className="mono">{a.prefix}</code> over{" "}
              {(a.new ? a.via : a.added).join(" and ").toUpperCase()}
            </li>
          ))}
        </ul>
      )}
      {host.no_routing && (
        <p className="mt-1.5 text-[13px]">
          <strong>Nothing announces these addresses.</strong> No OSPF or BGP is
          set up, so the router upstream needs static routes to each /32 (via
          this host's address on the shared link), or set up routing on the
          Network page's Routing tab first.
        </p>
      )}
      {host.problems.length > 0 && (
        <ul className="mt-1.5 list-disc pl-5 text-[13px]">
          {host.problems.map((p) => (
            <li key={p}>{p}</li>
          ))}
        </ul>
      )}
      {host.notes
        .filter((n) => !n.startsWith("Nothing announces"))
        .map((n) => (
          <p key={n} className="mt-1.5 text-[12.5px]">
            {n}
          </p>
        ))}
      {host.changed && (
        <div className="mt-2 flex flex-wrap items-center gap-2">
          <Button
            variant="primary"
            size="sm"
            disabled={!canStage || host.problems.length > 0}
            onClick={onStage}
          >
            <Network className="size-4" />
            Review and apply on the Network page
          </Button>
          <span className="text-[12px] text-fg-subtle">
            {canStage
              ? "Opens the same review as the Network page: the change is validated, applied, and reverted unless you confirm it."
              : "Applying network changes needs the network.write permission."}
          </span>
        </div>
      )}
    </Callout>
  );
}
