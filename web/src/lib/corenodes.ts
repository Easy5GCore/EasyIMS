// Which core node a BGP neighbor is, for a core that is a high-availability
// pair. The data is the packet core page's own query (GET /packet-core):
// ue_routing.neighbors carry core_node / core_role, ue_routing.core_peers
// are the core's BGP speakers from its manifest.

export interface CoreNodeInfo {
  node: string;
  role: string;
}

interface NeighborLike {
  address: string;
  core_node?: string;
  core_role?: string;
}

interface PeerLike {
  address: string;
  node?: string;
  hostname?: string;
  role?: string;
}

/** coreNodeText: "core node a, active"; empty when the neighbor is not a core node. */
export function coreNodeText(node?: string, role?: string): string {
  if (!node) return "";
  return role ? `core node ${node}, ${role}` : `core node ${node}`;
}

/** coreNodeMap indexes the neighbors that are core nodes by address. */
export function coreNodeMap(neighbors: NeighborLike[] | undefined): Map<string, CoreNodeInfo> {
  const m = new Map<string, CoreNodeInfo>();
  for (const n of neighbors ?? [])
    if (n.core_node) m.set(n.address, { node: n.core_node, role: n.core_role ?? "" });
  return m;
}

/** missingCorePeers: the core's BGP speakers that have no configured neighbor here. */
export function missingCorePeers<P extends PeerLike>(
  peers: P[] | undefined,
  neighbors: NeighborLike[] | undefined,
): P[] {
  const have = new Set((neighbors ?? []).map((n) => n.address));
  return (peers ?? []).filter((p) => p.address && !have.has(p.address));
}
