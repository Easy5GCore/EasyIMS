// Importing the subscribers of the linked EasyOpen5GS core: the words for each
// reason and state, what the preview counts mean, what a force overwrite
// replaces and keeps, how the import's progress and results read. Pure
// functions; tested in coreimport.test.ts. Nothing here ever sees a SIM key.
import type { Schemas } from "./api.ts";

export type CorePreview = Schemas["CorePreview"];
export type CoreEntry = Schemas["CoreEntry"];
export type CoreLinkState = Schemas["CoreLinkState"];
/** The import job's result (job.result): counts and rows, never keys. */
export interface ImportResult {
  created: number;
  overwritten: number;
  skipped: number;
  failed: number;
  ims_access_added: number;
  ims_access_failed: number;
  core_restart_needed: boolean;
  rows: { imsi: string; action: "created" | "overwritten" | "skipped" | "failed"; reason?: string }[];
}

/** Why a core subscriber is not imported, in words an operator can act on. */
export const reasons: Record<string, { word: string; explain: string }> = {
  no_msisdn: {
    word: "no MSISDN",
    explain:
      "The core has no phone number for this SIM, so IMS has no number to give it: it is not an IMS subscriber (data-only devices such as tablets). Add an MSISDN on EasyOpen5GS to import it.",
  },
  bad_msisdn: {
    word: "bad MSISDN",
    explain:
      "A phone number on the core is not 1 to 14 digits in international format (no +). Fix it on EasyOpen5GS.",
  },
  no_keys: {
    word: "no usable keys",
    explain:
      "The core holds no OPc or OP for this SIM, so there are no keys to copy.",
  },
  bad_imsi: {
    word: "bad IMSI",
    explain: "The IMSI is not 15 digits; the IMS HSS only takes 15-digit IMSIs.",
  },
  msisdn_in_use: {
    word: "number in use",
    explain:
      "A phone number belongs to a different subscriber in EasyIMS. Neither an import nor a force overwrite takes another subscriber's number: change one of them first.",
  },
};

export function reasonWord(r?: string) {
  return (r && reasons[r]?.word) || r || "";
}

export function reasonExplain(r?: string) {
  return (r && reasons[r]?.explain) || "";
}

/** What each status of the preview means. */
export const statuses: Record<
  CoreEntry["status"],
  { word: string; tone: "ok" | "info" | "warn" | "err" | "neutral"; explain: string }
> = {
  new: {
    word: "new",
    tone: "ok",
    explain: "Not in EasyIMS yet: an import creates it with the full IMS profile.",
  },
  existing: {
    word: "already in EasyIMS",
    tone: "info",
    explain:
      "An import skips it. A force overwrite replaces its SIM keys, AMF and phone numbers with the core's.",
  },
  not_eligible: {
    word: "not an IMS subscriber",
    tone: "neutral",
    explain: "It cannot be imported; the reason is shown.",
  },
  conflict: {
    word: "conflict",
    tone: "err",
    explain: "A phone number belongs to another EasyIMS subscriber.",
  },
};

/** What a force overwrite replaces, and what it keeps (shown to confirm it). */
export const overwriteReplaces = [
  "SIM keys (K, OPc; an OP is converted to OPc) and the AMF",
  "The phone number and any extra phone numbers",
  "The IMS profile is re-checked: the ims APN, the IMS subscription, and the default iFC and Sh templates where they are missing",
];
export const overwriteKeeps = [
  "Enabled or disabled, and the ICCID",
  "SIM secrets (PINs, PUKs, ADM1, OTA keys)",
  "Custom iFC, Sh and XCAP data, call forwarding and other call settings",
  "Voicemail PIN and messages (they follow a changed number)",
  "The sequence number (SQN): each HSS keeps its own; a new SIM resyncs by itself",
];

/** Why the import button is off, or "" when it can run. */
export function importBlocked(
  link: Pick<CoreLinkState, "linked" | "can_copy_keys" | "can_read_subscribers">,
  running: boolean,
): string {
  if (!link.linked) return "EasyIMS is not linked to an EasyOpen5GS core.";
  if (!link.can_read_subscribers)
    return "The link may not read subscribers: make a new pairing link on EasyOpen5GS.";
  if (!link.can_copy_keys) return keysScopeHelp;
  if (running) return "An import is running: wait for it to finish.";
  return "";
}

/** How to enable the SIM-keys scope: it is fixed when the pairing link is made. */
export const keysScopeHelp =
  "This link may not copy SIM keys. The permission is fixed when the pairing link is made, so it cannot be added to this link: on EasyOpen5GS make a new pairing link with “Let EasyIMS copy SIM keys” ticked, unlink here, and pair again with the new link.";

/** The scopes a link can carry, in words. */
export const scopeWords: Record<string, string> = {
  "link.peer": "Link upkeep (heartbeat, manifest, unlink)",
  "subscribers.read": "Read the subscriber list (no keys)",
  "subscribers.keys": "Copy SIM keys",
  "subscribers.ims_access": "Give subscribers the ims session on the core",
  "core.restart_mobility": "Restart the MME and AMF",
};

export function scopeWord(s: string) {
  return scopeWords[s] ?? s;
}

/** The one-line summary of a preview: "3 new · 11 already there · …". */
export function previewSummary(c: CorePreview["counts"]): string {
  const parts = [
    `${c.new} to add`,
    `${c.existing} already in EasyIMS (skipped)`,
  ];
  if (c.not_eligible) {
    parts.push(
      c.no_msisdn === c.not_eligible
        ? `${c.not_eligible} without an MSISDN (not IMS subscribers)`
        : `${c.not_eligible} not IMS subscribers (${c.no_msisdn} without an MSISDN)`,
    );
  }
  if (c.conflict) parts.push(`${c.conflict} in conflict`);
  return parts.join(" · ");
}

/** The banner on the Subscribers page; null when there is nothing to import. */
export function bannerText(c?: CorePreview["counts"]): string | null {
  if (!c || c.new === 0) return null;
  return `EasyOpen5GS has ${c.new} subscriber${c.new === 1 ? "" : "s"} not in EasyIMS.`;
}

/** The IMSIs a force overwrite targets: those the core changed since the
 *  import are pre-selected; the rest are opt-in. */
export function overwriteCandidates(entries: CoreEntry[]) {
  const ex = entries.filter((e) => e.status === "existing");
  return {
    all: ex.map((e) => e.imsi),
    preselected: ex.filter((e) => e.changed_on_core).map((e) => e.imsi),
  };
}

/** Progress (0-100) from a step detail such as "120 of 300 written". */
export function writtenProgress(detail?: string): number | null {
  const m = /(\d+) of (\d+) written/.exec(detail ?? "");
  if (!m) return null;
  const total = Number(m[2]);
  return total === 0 ? 100 : Math.min(100, Math.round((Number(m[1]) / total) * 100));
}

/** The results summary line. */
export function resultSummary(r: ImportResult): string {
  const parts = [`${r.created} created`];
  if (r.overwritten) parts.push(`${r.overwritten} overwritten`);
  parts.push(`${r.skipped} skipped`, `${r.failed} failed`);
  if (r.ims_access_added) parts.push(`${r.ims_access_added} given IMS access on the core`);
  return parts.join(" · ");
}

/** Reads a job's result without trusting its shape. */
export function parseResult(raw: unknown): ImportResult | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Partial<ImportResult>;
  if (typeof r.created !== "number" || !Array.isArray(r.rows)) return null;
  return r as ImportResult;
}

/** Rows to list in the results: failures first, then what was written. */
export function resultRows(r: ImportResult) {
  const rank: Record<string, number> = { failed: 0, skipped: 1, overwritten: 2, created: 3 };
  return [...r.rows].sort(
    (a, b) => (rank[a.action] ?? 9) - (rank[b.action] ?? 9) || a.imsi.localeCompare(b.imsi),
  );
}

/** A failed row's reason in words (reason codes get their word). */
export function rowReason(reason?: string): string {
  if (!reason) return "";
  return reasons[reason] ? reasons[reason].word : reason;
}

/** The last four digits: how IMSIs and numbers are named in messages. */
export function mask4(s: string): string {
  return s.length <= 4 ? s : "…" + s.slice(-4);
}
