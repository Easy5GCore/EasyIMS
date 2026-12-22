import { useQuery } from "@tanstack/react-query";
import { api, unwrap } from "@/lib/api";
import { PairDiagram as CorePairDiagram } from "@/coreha/PairDiagram";
import { imsModel, nodeRoles, transitInfo, type DiagramIdentity, type IMSBodyLike, type IMSLinkLike, type IMSPairLike } from "@/coreha/hapage";
import type { HAStatusLike } from "@/coreha/ha";

/**
 * The core's HA diagram, drawn here from what the core's own HA page draws
 * it from (GET /ha/core-diagram reads the core's GET /link/ha), so every
 * host of both pairs shows the same picture. This EasyIMS pair's part is
 * replaced by its own report of now: the core's copy is up to a minute old.
 */
interface CoreView {
  status?: { status?: unknown };
  node?: { self?: DiagramIdentity; peer?: DiagramIdentity } | null;
  ims?: IMSBodyLike;
  routing?: unknown;
}

export function useCoreDiagram(enabled: boolean) {
  return useQuery({ queryKey: ["ha-core-diagram"], queryFn: () => unwrap(api.GET("/ha/core-diagram")), refetchInterval: 3_000, enabled, retry: false });
}

/** withOwnPair puts this pair's report of now in place of the core's copy. */
export function withOwnPair(ims: IMSBodyLike | undefined, pair: IMSPairLike | null | undefined, at: string): IMSBodyLike | undefined {
  if (!ims?.link || !pair) return ims;
  const old = ims.link.pair ?? ({} as IMSPairLike);
  const link: IMSLinkLike = { ...ims.link, pair: { ...old, node: pair.node, at, nodes: pair.nodes, health: pair.health, service: pair.service } };
  return { ...ims, link };
}

/** CoreViewDiagram draws the core's diagram with this IMS node marked as This Host; null when the core's view is not available. */
export function CoreViewDiagram({ data, now, node }: { data: unknown; now: number; node: string }) {
  const b = data as { available?: boolean; view?: CoreView; pair?: IMSPairLike | null; at?: string } | undefined;
  const v = b?.available ? b.view : undefined;
  const s = v?.status?.status as HAStatusLike | undefined;
  if (!v || !s) return null;
  const idents = v.node?.self && v.node?.peer ? [v.node.self, v.node.peer] : undefined;
  const ims = imsModel(withOwnPair(v.ims, b?.pair, b?.at ?? ""), nodeRoles(s), now);
  const transit = transitInfo(v.routing as Parameters<typeof transitInfo>[0], s.routing?.upstream ?? "");
  return <CorePairDiagram status={s} now={now} identities={idents} ims={ims} area={transit.area} subnet={transit.subnet} here={{ product: "ims", node: node || "a" }} />;
}
