/**
 * The Network page's tabs, in order. /network?tab=<key> opens one (the
 * docs, IMS setup and Packet core link to them); no tab, or one it doesn't
 * know, opens Interfaces.
 */
export const networkTabs = [
  { key: "interfaces", label: "Interfaces" },
  { key: "bindings", label: "Service bindings" },
  { key: "routes", label: "Routes" },
  { key: "dns", label: "DNS" },
  { key: "firewall", label: "Firewall" },
  { key: "history", label: "History" },
] as const;

export type NetworkTab = (typeof networkTabs)[number]["key"];

/** networkTab reads a ?tab= value, defaulting to Interfaces. */
export function networkTab(v: unknown): NetworkTab {
  return networkTabs.find((t) => t.key === v)?.key ?? "interfaces";
}

/** validateNetworkSearch keeps a known tab; Interfaces needs none. */
export function validateNetworkSearch(s: Record<string, unknown>): {
  tab?: NetworkTab;
} {
  const tab = networkTab(s.tab);
  return tab === "interfaces" ? {} : { tab };
}

/** The search part of a link to a tab: Interfaces has none. */
export const networkSearch = (tab: NetworkTab): { tab?: NetworkTab } =>
  tab === "interfaces" ? {} : { tab };
