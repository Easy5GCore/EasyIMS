// The Call records page (ADR-0036): what each result, direction and field
// means, the list's query and CSV link, and the usage report's helpers.
// Mirrors internal/callrecords; tested by npm test (which checks every
// result, direction and CSV column has an explanation here).
import type { Schemas } from "./api";
import type { operations } from "../api/schema";
import type { Tone } from "./charging";
import { withBase } from "./env.ts";

export type CallRecord = Schemas["CallRecord"];
export type CallRecordSettings = Schemas["CallRecordSettings"];
export type CallUsage = Schemas["CallUsage"];
export type CallSubscriberUsage = Schemas["CallSubscriberUsage"];

/** The list's query (without paging). */
export type CallQuery = Omit<
  NonNullable<operations["listCallRecords"]["parameters"]["query"]>,
  "offset" | "limit"
>;

/** The filter as the form holds it: dates are YYYY-MM-DD in the browser's time zone. */
export interface CallFilter {
  number: string;
  from: string;
  to: string;
  result: NonNullable<CallQuery["result"]>;
  direction: NonNullable<CallQuery["direction"]>;
  access: NonNullable<CallQuery["access"]>;
  carrier: string;
}

export const emptyFilter = (): CallFilter => ({
  number: "",
  from: "",
  to: "",
  result: "",
  direction: "",
  access: "",
  carrier: "",
});

export const PAGE_SIZE = 50;

/** The retention limits (callrecords.CallRecordSettings.Validate). */
export const RETENTION_DAYS = { min: 1, max: 3650, def: 365 } as const;

/** How a call ended (callrecords Result*). */
export const RESULTS: Record<string, { label: string; tone: Tone; text: string }> = {
  answered: {
    label: "Answered",
    tone: "ok",
    text: "The called party (or the PSTN, or a service) answered with 200 OK. Duration counts from the answer to the hang-up.",
  },
  busy: {
    label: "Busy",
    tone: "warn",
    text: "The called party was on another call and refused this one (486 Busy Here or 600 Busy Everywhere).",
  },
  no_answer: {
    label: "No answer",
    tone: "warn",
    text: "The call rang but nobody answered in time (408 Request Timeout).",
  },
  cancelled: {
    label: "Cancelled",
    tone: "neutral",
    text: "The caller hung up before it was answered (487 Request Terminated after a CANCEL).",
  },
  declined: {
    label: "Declined",
    tone: "warn",
    text: "The called party rejected the call (603 Decline).",
  },
  unreachable: {
    label: "Unreachable",
    tone: "warn",
    text: "The called subscriber has no registered phone (480 Temporarily Unavailable): switched off, out of coverage or not registered for IMS.",
  },
  failed: {
    label: "Failed",
    tone: "err",
    text: "The call failed for another reason: an unknown number, a refused or unreachable carrier, a media problem, a charging refusal or an internal error. The SIP code and reason say which.",
  },
};

/** Who the call was between (callrecords Dir*). */
export const DIRECTIONS: Record<string, { label: string; text: string }> = {
  onnet: { label: "On-net", text: "Between two subscribers of this IMS." },
  pstn_out: { label: "PSTN out", text: "A subscriber called a number on the telephone network through the PSTN gateway and a carrier." },
  pstn_in: { label: "PSTN in", text: "Someone on the telephone network called a subscriber through a carrier and the PSTN gateway." },
  pbx_out: { label: "PBX out", text: "A subscriber called a linked PBX's extension." },
  pbx_in: { label: "PBX in", text: "A linked PBX's phone called a subscriber." },
  service: { label: "Service", text: "A short code the PSTN gateway answers itself (test services)." },
};

/** The access networks (P-Access-Network-Info). */
export const ACCESS: Record<string, string> = {
  lte: "VoLTE: 4G (E-UTRAN)",
  nr: "VoNR: 5G (NR)",
  wifi: "VoWiFi: Wi-Fi calling",
};

/** Every field of a record (and CSV column), with what it means. */
export const FIELDS: { key: string; label: string; text: string }[] = [
  { key: "id", label: "ID", text: "The record's number in EasyIMS." },
  { key: "call_id", label: "Call-ID", text: "The SIP Call-ID of the call's IMS leg: the key that finds the call in the SIP trace and in the charging records." },
  { key: "started_at", label: "Started", text: "When the INVITE reached the S-CSCF (UTC; the accounting has one-second resolution)." },
  { key: "answered_at", label: "Answered", text: "When the call was answered; empty if it never was." },
  { key: "ended_at", label: "Ended", text: "The hang-up of an answered call, or the failure that ended the setup of an unanswered one. Empty while a call is still going." },
  { key: "setup_ms", label: "Setup", text: "Milliseconds from the INVITE to the answer (or the failure), with the accounting's one-second resolution." },
  { key: "duration_s", label: "Duration", text: "Seconds from the answer to the hang-up; empty for an unanswered call or one whose hang-up was never seen." },
  { key: "from", label: "From", text: "The calling number or user part, without +." },
  { key: "to", label: "To", text: "The number or user part as dialled, without +. A forwarded call keeps the number first dialled." },
  { key: "direction", label: "Direction", text: "Who the call was between: on-net, PSTN out, PSTN in, PBX or a gateway service. See Directions." },
  { key: "access_from", label: "Caller's access", text: "The caller's access network from P-Access-Network-Info: lte (VoLTE), nr (VoNR) or wifi (VoWiFi). Empty when unknown or not a phone (a PSTN caller)." },
  { key: "access_to", label: "Callee's access", text: "The called party's access network, the same way, read from its answer." },
  { key: "result", label: "Result", text: "How the call ended; each result is explained under Results." },
  { key: "sip_code", label: "SIP code", text: "The final SIP response: 200 for an answered call, the failure's code otherwise." },
  { key: "sip_reason", label: "SIP reason", text: "The reason phrase that came with the code." },
  { key: "forwarded_to", label: "Forwarded to", text: "The number a call forwarding service diverted the call to; empty when it was not forwarded." },
  { key: "voicemail", label: "Voicemail", text: "true when the call ended in a voicemail box." },
  { key: "video", label: "Video", text: "true when the call carried video: the caller offered it and the callee answered with it." },
  { key: "carrier", label: "Carrier", text: "The PSTN carrier that carried the call (from the gateway's call detail record); empty for other calls." },
  { key: "state", label: "State", text: "open: answered and not hung up yet. final: complete (a call whose hang-up was not seen within six hours is closed without an end)." },
  { key: "in_trace", label: "In trace", text: "true when the SIP trace still holds the call's messages (the trace keeps a few days, and only records while a trace session is running)." },
  { key: "charged", label: "Charged", text: "true when the call has a charging record (Charging, Charged calls)." },
];

/** fieldText is what a field means ("" for an unknown one). */
export const fieldText = (key: string) =>
  FIELDS.find((f) => f.key === key)?.text ?? "";

/** localMidnight is the ISO time of midnight of a YYYY-MM-DD date in the browser's time zone, days later. */
export function localMidnight(date: string, days = 0): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date);
  if (!m) return "";
  return new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]) + days).toISOString();
}

/** filterError says why the filter can't be used ("" when it can). */
export function filterError(f: CallFilter): string {
  if (f.from && !localMidnight(f.from)) return "From is not a date.";
  if (f.to && !localMidnight(f.to)) return "To is not a date.";
  if (f.from && f.to && f.to < f.from) return "To is before From.";
  if (f.number.trim().length > 64) return "The number search is at most 64 characters.";
  if (f.carrier.trim().length > 64) return "The carrier is at most 64 characters.";
  return "";
}

/** callQuery is the API query of a filter: blank fields left out, From from midnight, To through the end of its day. */
export function callQuery(f: CallFilter): CallQuery {
  const q: CallQuery = {};
  const n = f.number.trim();
  if (n) q.number = n;
  if (f.from) q.from = localMidnight(f.from);
  if (f.to) q.to = localMidnight(f.to, 1);
  if (f.result) q.result = f.result;
  if (f.direction) q.direction = f.direction;
  if (f.access) q.access = f.access;
  if (f.carrier.trim()) q.carrier = f.carrier.trim();
  return q;
}

/** exportHref is the CSV export of the filtered records (all pages, newest first). */
export function exportHref(f: CallFilter): string {
  const q = new URLSearchParams(callQuery(f) as Record<string, string>).toString();
  return withBase("/api/v1/call-records-export") + (q ? "?" + q : "");
}

/** durationLabel is a talk time as m:ss (h:mm:ss past an hour), "—" without one. */
export function durationLabel(s?: number | null): string {
  if (s === undefined || s === null || s < 0) return "—";
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = String(s % 60).padStart(2, "0");
  return h ? `${h}:${String(m).padStart(2, "0")}:${sec}` : `${m}:${sec}`;
}

/** minutesLabel is a total talk time in minutes with one decimal ("12.5 min"). */
export function minutesLabel(s: number): string {
  return `${(s / 60).toLocaleString("en-US", { maximumFractionDigits: 1 })} min`;
}

/** accessLabel shows a comma-separated access set ("lte,nr" as "LTE, NR"), "—" when empty. */
export function accessLabel(a: string): string {
  if (!a) return "—";
  return a
    .split(",")
    .map((x) => (x === "wifi" ? "Wi-Fi" : x.toUpperCase()))
    .join(", ");
}

/** usageRange is the report's period: the last `days` days to the end of today, as YYYY-MM-DD in the browser's time zone. */
export function usageRange(days: number, now = new Date()): { from: string; to: string } {
  const ymd = (d: Date) =>
    `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
  const from = new Date(now.getFullYear(), now.getMonth(), now.getDate() - (days - 1));
  return { from: ymd(from), to: ymd(now) };
}

/** retentionError says why retention can't be saved ("" when it can). */
export function retentionError(days: number): string {
  if (!Number.isInteger(days) || days < RETENTION_DAYS.min || days > RETENTION_DAYS.max)
    return `Keep records between ${RETENTION_DAYS.min} and ${RETENTION_DAYS.max} days.`;
  return "";
}
