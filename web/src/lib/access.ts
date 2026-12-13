// The access a UE reaches the IMS over: LTE, 5G NR or Wi-Fi (any non-3GPP
// access), as the server classifies P-Access-Network-Info (internal/ims
// ParsePANI, the P-CSCF's route UE_ON_NR). Shared by the subscriber,
// Overview and Health badges and the SIP trace's access filter, so they
// all use the same words. No React here: `node --test` runs the tests.

export type Access = "lte" | "nr" | "wifi";

/** Display order, as the trace filter offers them. */
export const ACCESSES: readonly Access[] = ["nr", "lte", "wifi"];

/** The radio, in plain words (subscriber badges, Overview counts). */
export const accessLabel: Record<Access, string> = {
  lte: "LTE",
  nr: "5G NR",
  wifi: "Wi-Fi",
};

/** The voice service over it (the SIP trace). */
export const serviceLabel: Record<Access, string> = {
  lte: "VoLTE",
  nr: "VoNR",
  wifi: "VoWiFi",
};

/** Badge tones, the same on every page. */
export const accessTone = {
  lte: "info",
  nr: "accent",
  wifi: "neutral",
} as const;

export function isAccess(v: unknown): v is Access {
  return v === "lte" || v === "nr" || v === "wifi";
}

const aliases: Record<string, Access> = {
  lte: "lte",
  volte: "lte",
  nr: "nr",
  vonr: "nr",
  wifi: "wifi",
  vowifi: "wifi",
  "wi-fi": "wifi",
};

/**
 * parseAccessParam reads the trace URL's access filter: "nr,wifi" (or the
 * service names, "VoNR,VoWiFi", any case), or a list of them. Unknown
 * values are dropped; the result is in display order without repeats.
 */
export function parseAccessParam(v: unknown): Access[] {
  const raw = Array.isArray(v) ? v : [v];
  const seen = new Set<Access>();
  for (const x of raw) {
    if (typeof x !== "string") continue;
    for (const part of x.split(",")) {
      const a = aliases[part.trim().toLowerCase()];
      if (a) seen.add(a);
    }
  }
  return ACCESSES.filter((a) => seen.has(a));
}

/** formatAccessParam writes the filter for the URL; undefined when empty. */
export function formatAccessParam(list: readonly Access[]): string | undefined {
  const out = ACCESSES.filter((a) => list.includes(a));
  return out.length ? out.join(",") : undefined;
}

/** toggleAccess turns one access on or off in the filter. */
export function toggleAccess(list: readonly Access[], a: Access): Access[] {
  const on = list.includes(a);
  return ACCESSES.filter((x) => (x === a ? !on : list.includes(x)));
}

export interface AccessSummary {
  /** One group per side shown, originating first; each group's accesses
   * in the order the dialog named them. Empty: no UE said. */
  groups: Access[][];
  /** "VoNR → VoWiFi", "VoLTE", "VoNR + VoWiFi" or "". */
  text: string;
  /** Who is on what, in a sentence. */
  title: string;
}

const sameSet = (a: Access[], b: Access[]) =>
  a.length === b.length && a.every((x) => b.includes(x));

const listText = (l: Access[]) => l.map((a) => serviceLabel[a]).join(" + ");
const radioText = (l: Access[]) => l.map((a) => accessLabel[a]).join(" and ");

const sideNames: Record<string, [string, string]> = {
  call: ["The caller", "the called party"],
  message: ["The sender", "the recipient"],
  subscription: ["The subscriber", "the notifier"],
};

/**
 * accessSummary describes a dialog's access for the trace list: the
 * originating side (MO) and the terminating side (MT). One group when only
 * one side is known or both are on the same access; two, joined by an
 * arrow, for a mixed call ("VoWiFi → VoNR").
 */
export function accessSummary(
  mo: readonly string[] | undefined,
  mt: readonly string[] | undefined,
  kind = "call",
): AccessSummary {
  const a = (mo ?? []).filter(isAccess);
  const b = (mt ?? []).filter(isAccess);
  const [moName, mtName] = sideNames[kind] ?? [
    "The originating side",
    "the terminating side",
  ];
  if (!a.length && !b.length) return { groups: [], text: "", title: "" };
  if (kind === "registration") {
    const all = [...a, ...b.filter((x) => !a.includes(x))];
    return {
      groups: [all],
      text: listText(all),
      title: `Registered over ${radioText(all)}`,
    };
  }
  if (a.length && b.length) {
    if (sameSet(a, b))
      return {
        groups: [a],
        text: listText(a),
        title: `${moName} and ${mtName} are both on ${radioText(a)}`,
      };
    return {
      groups: [a, b],
      text: `${listText(a)} → ${listText(b)}`,
      title: `${moName} is on ${radioText(a)}, ${mtName} on ${radioText(b)}`,
    };
  }
  if (a.length)
    return {
      groups: [a],
      text: listText(a),
      title: `${moName} is on ${radioText(a)}; ${mtName} is no UE or said nothing`,
    };
  return {
    groups: [b],
    text: listText(b),
    title: `${mtName[0].toUpperCase()}${mtName.slice(1)} is on ${radioText(b)}; ${moName.toLowerCase()} is no UE or said nothing`,
  };
}

/** Where a ladder column's access comes from (Participant.access_from). */
export type AccessFrom = "dialog" | "earlier";

/** Where the P-CSCF learnt a registered UE's access (UEAccess.source). */
export type AccessSource = "sip" | "rx" | "n5" | "none";

/** The source in a few words (subscriber page, Wi-Fi Calling, Health). */
export const sourceLabel: Record<AccessSource, string> = {
  sip: "phone (SIP)",
  rx: "PCRF (Rx)",
  n5: "PCF (N5)",
  none: "not said",
};

/** The source in a sentence, for hover titles. */
export const sourceTitle: Record<AccessSource, string> = {
  sip: "The phone named its access in its own SIP (the P-Access-Network-Info header of its last request).",
  rx: "The packet core's PCRF reported the access on Rx (a Re-Auth-Request with IP-CAN_CHANGE), newer than the phone's last SIP.",
  n5: "The packet core's PCF reported the access on N5 (an ACCESS_TYPE_CHANGE notification), newer than the phone's last SIP.",
  none: "The phone has not named its access (no P-Access-Network-Info) and the packet core has not reported it: counted as LTE.",
};

export function isAccessSource(v: unknown): v is AccessSource {
  return v === "sip" || v === "rx" || v === "n5" || v === "none";
}

/** The packet core's last report of a UE's access (UEAccess.policy). */
export interface PolicyReport {
  source: "rx" | "n5";
  at: string;
  access?: string;
  access_type?: string;
  rat_type?: string;
  access_gateway?: string;
  user_location?: string;
}

/**
 * policyText describes the packet core's report in one line, without its
 * time: "Wi-Fi · Non-3GPP-EPS (6) · WLAN (0) · gateway 192.0.2.7". Parts
 * the report did not carry are left out.
 */
export function policyText(p: PolicyReport): string {
  const parts: string[] = [];
  if (isAccess(p.access)) parts.push(accessLabel[p.access]);
  else parts.push("no access named");
  if (p.access_type) parts.push(p.access_type);
  if (p.rat_type) parts.push(p.rat_type);
  if (p.access_gateway) parts.push(`gateway ${p.access_gateway}`);
  if (p.user_location) parts.push(`location ${p.user_location}`);
  return parts.join(" · ");
}

/** What the GUI says when the packet core sent no report for a UE. */
export const noPolicyText =
  "none: the packet core has not reported this phone's access (Open5GS never does), so it comes from the phone's SIP";
