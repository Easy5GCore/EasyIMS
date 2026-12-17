// The Wi-Fi Calling page (ADR-0028): its sections and the links into
// them, the request bodies its settings are saved with, and its setup
// checklist. Pure, so node --test can run it.
//
// One source of truth per setting:
// - QoS for phones on Wi-Fi and the ePDG check are the IMS site's `wifi`
//   section: PUT /wifi saves them to the site draft, deployed with the site.
// - Wi-Fi calling on/off and the ePDG are the packet core profile's
//   `vowifi` and `epdg`: PUT /packet-core/profile saves them at once (they
//   only shape the core requirements and checks; no file changes).

/** The page's sections, in order. /wifi?section=<key> opens one; Review
 * and Deploy are only reached from the page itself. */
export const wifiSections = [
  { key: "overview", title: "Overview" },
  { key: "core", title: "Core and ePDG" },
  { key: "qos", title: "Call QoS" },
  { key: "check", title: "ePDG check" },
  { key: "checklist", title: "Setup checklist" },
  { key: "review", title: "Review" },
  { key: "deploy", title: "Deploy" },
] as const;

export type WiFiSection = (typeof wifiSections)[number]["key"];
export type WiFiLinkSection = Exclude<WiFiSection, "review" | "deploy">;

/** wifiSection reads a ?section= value: a section a link may open, else
 * the Overview. */
export function wifiSection(v: unknown): WiFiLinkSection {
  const s = wifiSections.find((x) => x.key === v)?.key;
  return s && s !== "review" && s !== "deploy" ? s : "overview";
}

/** validateWiFiSearch keeps a section a link may open (the Overview needs
 * none). */
export function validateWiFiSearch(s: Record<string, unknown>): {
  section?: WiFiLinkSection;
} {
  const section = wifiSection(s.section);
  return section === "overview" ? {} : { section };
}

/** wifiSearch is the search of a link to a section. */
export function wifiSearch(section: WiFiLinkSection): { section?: WiFiLinkSection } {
  return section === "overview" ? {} : { section };
}

/* ---------- settings ---------- */

export type WiFiQoS = "off" | "cellular";

/** The site's wifi section, as PUT /wifi takes it. */
export interface WiFiSettings {
  qos: WiFiQoS;
  epdg_probe: { enabled: boolean; address: string; resolver: string };
}

/** wifiBody is the PUT /wifi body: exactly the site's wifi fields, with
 * the read-only $schema and anything else the GET added left out. Sites
 * saved before Wi-Fi calling get the server's defaults (DefaultWiFi). */
export function wifiBody(w: {
  qos?: string;
  epdg_probe?: { enabled?: boolean; address?: string; resolver?: string };
}): WiFiSettings {
  return {
    qos: w.qos === "cellular" ? "cellular" : "off",
    epdg_probe: {
      enabled: w.epdg_probe?.enabled ?? false,
      address: (w.epdg_probe?.address ?? "").trim(),
      resolver: (w.epdg_probe?.resolver ?? "").trim(),
    },
  };
}

export type EPDGKind = "vectorcore" | "osmo" | "generic";

/** The ePDGs the Wi-Fi calling requirements are written for. */
export const epdgOptions: { value: EPDGKind; label: string }[] = [
  { value: "vectorcore", label: "vectorcore-ePDG + vectorcore-aaa" },
  { value: "osmo", label: "osmo-epdg + strongswan-epdg" },
  { value: "generic", label: "Another ePDG (standards)" },
];

export function epdgLabel(e: string | undefined): string {
  return epdgOptions.find((o) => o.value === (e || "vectorcore"))?.label ?? e ?? "";
}

/** The packet core profile, as GET /packet-core returns it. */
export interface CoreProfileLike {
  core: "open5gs" | "generic";
  version: "2.7" | "2.8";
  volte: boolean;
  vonr: boolean;
  vowifi: boolean;
  epdg?: EPDGKind;
  acks?: Record<string, unknown> | null;
  metrics?: MetricsTarget[] | null;
}

/** Where one core function's Prometheus metrics are read (read-only). */
export interface MetricsTarget {
  nf: "mme" | "amf" | "smf" | "upf" | "pcf";
  address: string;
}

/** The PUT /packet-core/profile body. */
export interface ProfileBody {
  core: CoreProfileLike["core"];
  version: CoreProfileLike["version"];
  volte: boolean;
  vonr: boolean;
  vowifi: boolean;
  epdg: EPDGKind;
  acks: string[];
  metrics: MetricsTarget[];
}

/** profileBody changes only what the patch names: the PUT replaces the
 * whole profile, so the core type, release, VoLTE/VoNR and the confirmed
 * manual items are sent back as they are. */
export function profileBody(
  p: CoreProfileLike,
  patch: {
    vowifi?: boolean;
    epdg?: EPDGKind;
    acks?: string[];
    metrics?: MetricsTarget[];
  } = {},
): ProfileBody {
  return {
    core: p.core,
    version: p.version,
    volte: p.volte,
    vonr: p.vonr,
    vowifi: patch.vowifi ?? p.vowifi,
    epdg: patch.epdg ?? p.epdg ?? "vectorcore",
    acks: patch.acks ?? Object.keys(p.acks ?? {}),
    metrics: patch.metrics ?? p.metrics ?? [],
  };
}

/** toggleAck confirms a manual item, or takes the confirmation back. */
export function toggleAck(acks: string[], id: string): string[] {
  return acks.includes(id) ? acks.filter((a) => a !== id) : [...acks, id];
}

/* ---------- setup checklist ---------- */

export type CheckResult = "pass" | "warn" | "fail" | "skip";

export interface RequirementLike {
  id: number;
  key?: string;
  title: string;
}

export interface CheckLike {
  id: string;
  result: CheckResult;
}

/** What the operator does outside EasyIMS, in order. Each step shows the
 * core requirement rows with these keys (GET /packet-core's sheet) and
 * the results of these packet core checks; ack is the manual item the
 * administrator confirms. */
export const checklistSteps = [
  {
    key: "core",
    rows: ["wifi_core", "wifi_apn", "wifi_access"],
    checks: ["wifi_ipv6", "wifi_apn"],
  },
  { key: "epdg", rows: ["wifi_epdg"], checks: ["wifi_epdg"] },
  { key: "dns", rows: ["wifi_dns"], checks: ["ack_wifi_dns"], ack: "wifi_dns" },
  {
    key: "handsets",
    rows: ["wifi_handsets"],
    checks: ["ack_wifi_handsets"],
    ack: "wifi_handsets",
  },
] as const satisfies readonly {
  key: string;
  rows: readonly string[];
  checks: readonly string[];
  ack?: string;
}[];

export type ChecklistKey = (typeof checklistSteps)[number]["key"];

/** stepTitle names a step for the core and ePDG in the profile. */
export function stepTitle(key: ChecklistKey, p: Pick<CoreProfileLike, "core" | "epdg">): string {
  switch (key) {
    case "core":
      return p.core === "open5gs"
        ? "Open5GS: S2b, S6b and SWx, and the ims APN"
        : "The packet core: S2b, S6b and SWx, and the ims APN";
    case "epdg":
      return `The ePDG: ${epdgLabel(p.epdg)}`;
    case "dns":
      return "The ePDG's DNS record on the Wi-Fi network";
    case "handsets":
      return "Handsets";
  }
}

/** worst is a step's overall result: any fail, else any warn, else pass
 * when something passed; undefined when nothing was checked. */
export function worst(results: CheckResult[]): CheckResult | undefined {
  if (results.includes("fail")) return "fail";
  if (results.includes("warn")) return "warn";
  if (results.includes("pass")) return "pass";
  if (results.includes("skip")) return "skip";
  return undefined;
}

/** checklist resolves the steps against the sheet, the last check run and
 * the confirmed manual items (a confirmation counts before any run). */
export function checklist<R extends RequirementLike, C extends CheckLike>(
  sheet: R[],
  checks: C[] | undefined,
  acks: string[] = [],
) {
  return checklistSteps.map((s) => {
    const rows = s.rows
      .map((k) => sheet.find((r) => r.key === k))
      .filter((r): r is R => !!r);
    const found = (checks ?? []).filter((c) => (s.checks as readonly string[]).includes(c.id));
    const ack = "ack" in s ? s.ack : undefined;
    const result: CheckResult | undefined =
      worst(found.map((c) => c.result)) ?? (ack && acks.includes(ack) ? "pass" : undefined);
    return { key: s.key as ChecklistKey, ack, rows, checks: found, result };
  });
}
