/**
 * The Network page's tabs, in order. /network?tab=<key> opens one (the
 * docs, IMS setup and Packet core link to them); no tab, or one it doesn't
 * know, opens Interfaces.
 */
export const networkTabs = [
  { key: "interfaces", label: "Interfaces" },
  { key: "bindings", label: "Service bindings" },
  { key: "routes", label: "Routes" },
  { key: "routing", label: "Dynamic routing" },
  { key: "dns", label: "DNS" },
  { key: "firewall", label: "Firewall" },
  { key: "history", label: "History" },
] as const;

export type NetworkTab = (typeof networkTabs)[number]["key"];

/** networkTab reads a ?tab= value, defaulting to Interfaces. */
export function networkTab(v: unknown): NetworkTab {
  return networkTabs.find((t) => t.key === v)?.key ?? "interfaces";
}

/** A routing secret's name (network.routing.<ospf|bgp>.<id>), as the
 * Secrets page links to it: ?tab=routing&rotate=<name> opens its Rotate
 * dialog. */
const routingSecret = /^network\.routing\.(ospf|bgp)\.[\w.:-]{1,64}$/;

/** validateNetworkSearch keeps a known tab (Interfaces needs none) and,
 * on Dynamic routing, a routing secret to rotate. */
export function validateNetworkSearch(s: Record<string, unknown>): {
  tab?: NetworkTab;
  rotate?: string;
} {
  const tab = networkTab(s.tab);
  if (tab === "interfaces") return {};
  if (tab === "routing" && typeof s.rotate === "string" && routingSecret.test(s.rotate))
    return { tab, rotate: s.rotate };
  return { tab };
}

/** The search part of a link to a tab: Interfaces has none. */
export const networkSearch = (tab: NetworkTab): { tab?: NetworkTab } =>
  tab === "interfaces" ? {} : { tab };
