import { useQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { stageNetworkModel } from "@/lib/networkstage";
import { poolSummary, todoText } from "@/lib/poolroutes";
import {
  Badge,
  Button,
  Callout,
  Card,
  CardHeader,
  Table,
  Td,
  Th,
} from "@/components/ui";

type Change = Schemas["CorePoolRouteChange"];

const actionText: Record<Change["action"], string> = {
  add: "Add",
  ok: "In step",
  update: "Change next hop",
  remove: "Remove",
};

/**
 * PoolRoutesCard: for a core that does not announce its UE pools over BGP
 * (L2, or L3 with BGP off), the static routes EasyIMS proposes, one per
 * pool, via the core's UPF address. The update is staged on the Network
 * page: nothing changes until the operator reviews and applies it there.
 */
export function PoolRoutesCard() {
  const can = useCan();
  const navigate = useNavigate();
  const q = useQuery({
    queryKey: ["packet-core-pool-routes"],
    queryFn: () => unwrap(api.GET("/packet-core/pool-routes")),
    enabled: can("network.read"),
    refetchInterval: 30_000,
  });
  const d = q.data;
  if (!d || !d.known) return null;
  const p = d.plan;
  const sum = poolSummary(p);
  const stage = () => {
    const { $schema: _ignored, ...model } = p.model as typeof p.model & {
      $schema?: string;
    };
    stageNetworkModel(model);
    void navigate({ to: "/network" });
  };
  return (
    <Card>
      <CardHeader
        title="Core UE pool routes"
        description="The phones' addresses live on the core's UPF. When the core does not announce them over BGP, this host needs a static route for each pool, through the UPF's address. They are proposed here and applied only through the Network page's review."
        actions={<Badge tone={sum.tone}>{sum.label}</Badge>}
      />
      <div className="space-y-3 p-4">
        {!p.needed ? (
          <p className="text-[13px] text-fg-muted">
            This core announces its UE pools over BGP, so EasyIMS learns them
            from the session and no static route is proposed. The BGP settings
            and the fallback route on the Network page keep working as before.
          </p>
        ) : (
          <>
            <p className="text-[13px] text-fg-muted">
              The core is in {d.core.mode === "l2" ? "L2" : "L3"} mode and
              names {p.next_hop || "no address"} (its UPF) as the next hop for
              its {d.core.pools.length} UE pool
              {d.core.pools.length === 1 ? "" : "s"}.
            </p>
            {p.notes.map((n) => (
              <p key={n} className="text-[13px] text-fg-muted">
                {n}
              </p>
            ))}
            {p.problems.length > 0 && (
              <Callout tone="warn">{p.problems.join(" ")}</Callout>
            )}
            {p.changes.length > 0 && (
              <Table>
                <thead>
                  <tr>
                    <Th>UE pool</Th>
                    <Th>Next hop</Th>
                    <Th>State</Th>
                  </tr>
                </thead>
                <tbody>
                  {p.changes.map((c) => (
                    <tr key={`${c.action}-${c.pool}`}>
                      <Td className="mono">{c.pool}</Td>
                      <Td className="mono">
                        {c.action === "remove"
                          ? c.current
                          : c.gateway || c.current || "default route"}
                      </Td>
                      <Td>
                        <Badge tone={c.action === "ok" ? "ok" : "warn"}>
                          {actionText[c.action]}
                        </Badge>
                        {c.note && (
                          <span className="ml-2 text-[12px] text-fg-muted">
                            {c.note}
                          </span>
                        )}
                      </Td>
                    </tr>
                  ))}
                </tbody>
              </Table>
            )}
            {p.router_needs.length > 0 && (
              <div className="space-y-1.5">
                <h4 className="text-[13px] font-semibold">
                  The site router must route these too (read-only)
                </h4>
                <p className="text-[12.5px] text-fg-muted">
                  The UPF is not on this host's subnet, so the router between
                  them has to send each UE pool to the UPF. EasyIMS cannot set
                  this: configure it on the router.
                </p>
                <ul className="mono text-[12.5px]">
                  {p.router_needs.map((r) => (
                    <li key={r.pool}>
                      {r.pool} via {r.next_hop}
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {!sum.todo.add && !sum.todo.update && !sum.todo.remove ? null : (
              <div className="flex items-center gap-3">
                <Button
                  variant="primary"
                  onClick={stage}
                  disabled={!can("network.write") || p.problems.length > 0}
                  title="Stages the routes as pending changes on the Network page; nothing is applied until you review and apply them there"
                >
                  {todoText(sum.todo)}
                </Button>
                <span className="text-[12.5px] text-fg-muted">
                  Opens the Network page with these routes as pending changes
                  to review and apply.
                </span>
              </div>
            )}
          </>
        )}
        <p className="text-[12px] text-fg-subtle">
          From the core's manifest, last seen {d.core.seen_at || "never"}.
        </p>
      </div>
    </Card>
  );
}
