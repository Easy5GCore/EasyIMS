import { useQuery } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "@/lib/api";
import { useCan } from "@/lib/auth";
import { coreNodeMap, coreNodeText, missingCorePeers } from "@/lib/corenodes";
import { Badge, Table, Td, Th } from "@/components/ui";

type Routing = Schemas["CoreUERouting"];

const roleTone = (role?: string): "ok" | "warn" | "neutral" =>
  role === "active" || role === "single" || role === "floating"
    ? "ok"
    : role === "standby"
      ? "neutral"
      : "warn";

/** CoreNodeBadge: "core node a, active" next to a BGP neighbor that is a core node. */
export function CoreNodeBadge({ node, role }: { node?: string; role?: string }) {
  const text = coreNodeText(node, role);
  if (!text) return null;
  return (
    <Badge
      tone={roleTone(role)}
      className="ml-2"
      title="The linked core is a high-availability pair; only the active node announces the UE pools"
    >
      {text}
    </Badge>
  );
}

/** useCoreNodes: the neighbors of this host that are core nodes, by address.
 * It reuses the packet core page's query, so it costs nothing when that is cached. */
export function useCoreNodes() {
  const can = useCan();
  const q = useQuery({
    queryKey: ["packet-core"],
    queryFn: () => unwrap(api.GET("/packet-core")),
    enabled: can("config.read"),
    staleTime: 30_000,
  });
  const r = q.data?.ue_routing;
  return { routing: r, nodes: coreNodeMap(r?.neighbors) };
}

/** CoreNeighborsList: the BGP neighbors the UE routing view knows, with the
 * core node and role of each, and a line for the pair. */
export function CoreNeighborsList({ r }: { r: Routing }) {
  const missing = missingCorePeers(r.core_peers, r.neighbors);
  if (r.neighbors.length === 0 && !r.core_pair && missing.length === 0) return null;
  return (
    <div className="space-y-1.5">
      <h4 className="text-[13px] font-semibold">BGP neighbors configured here</h4>
      {r.core_pair && (
        <p className="text-[12.5px] text-fg-muted">
          The core is an active/standby pair: only the active node announces the UE pools, so
          each node needs its own BGP neighbor here.
        </p>
      )}
      <Table>
        <thead>
          <tr>
            <Th>Neighbor</Th>
            <Th>Core node</Th>
            <Th>Remote AS</Th>
            <Th>State</Th>
          </tr>
        </thead>
        <tbody>
          {r.neighbors.map((n) => (
            <tr key={n.address}>
              <Td className="mono">{n.address}</Td>
              <Td>
                {n.core_node ? (
                  <CoreNodeBadge node={n.core_node} role={n.core_role} />
                ) : (
                  <span className="text-fg-subtle">not a core node</span>
                )}
              </Td>
              <Td className="mono">{n.remote_asn}</Td>
              <Td>
                <Badge tone={n.state === "Established" ? "ok" : n.shutdown ? "neutral" : "warn"}>
                  {n.shutdown ? "shut down" : n.state || "unknown"}
                </Badge>
              </Td>
            </tr>
          ))}
          {missing.map((p) => (
            <tr key={`missing-${p.address}`}>
              <Td className="mono">{p.address}</Td>
              <Td>
                <CoreNodeBadge node={p.node || "?"} role={p.role} />
              </Td>
              <Td className="text-fg-subtle">—</Td>
              <Td>
                <Badge tone="err">Missing</Badge>
                <span className="ml-2 text-[12px] text-fg-muted">
                  {p.hostname ? `${p.hostname}: ` : ""}no BGP neighbor is configured for this node
                </span>
              </Td>
            </tr>
          ))}
        </tbody>
      </Table>
    </div>
  );
}
