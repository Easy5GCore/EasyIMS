import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { keepPreviousData, useMutation, useQuery } from "@tanstack/react-query";
import { Copy, Wand2 } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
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
 * Nothing is configured on the host from here.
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
            The /32s sit on a dummy interface and OSPF or BGP announces them,
            so the subnet must not be a network that is connected to this
            host or one of the UE pools.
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
            {plan.configure.length > 0 && (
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
