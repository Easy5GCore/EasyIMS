// The Charging page's "Charged calls" view (ADR-0031, amendment "Charging
// records"): what each result and field means, the list's query and the
// CSV export link, and the retention limits. Mirrors internal/chargingrec;
// tested by npm test (which checks every result and CSV column has an
// explanation here).
import type { Schemas } from "./api";
import type { operations } from "../api/schema";
import type { Tone } from "./charging";
import { withBase } from "./env.ts";

export type ChargingRecord = Schemas["ChargingRecord"];
export type ChargingRecordPage = Schemas["ChargingRecordPage"];
export type ChargingRecordSettings = Schemas["ChargingRecordSettings"];
export type ChargingRecordCollector = Schemas["ChargingRecordCollector"];
/** The list's query (without paging). */
export type RecordQuery = Omit<
  NonNullable<operations["listChargingRecords"]["parameters"]["query"]>,
  "offset" | "limit"
>;

/** The filter as the form holds it: dates are YYYY-MM-DD in the browser's time zone. */
export interface RecordFilter {
  subscriber: string;
  from: string;
  to: string;
  mode: NonNullable<RecordQuery["mode"]>;
  result: NonNullable<RecordQuery["result"]>;
  kind: NonNullable<RecordQuery["kind"]>;
}

export const emptyFilter = (): RecordFilter => ({
  subscriber: "",
  from: "",
  to: "",
  mode: "",
  result: "",
  kind: "",
});

export const PAGE_SIZE = 50;

/** The retention limits (chargingrec.SaveSettings). */
export const RETENTION_DAYS = { min: 1, max: 3650, def: 90 } as const;
export const MAX_RECORDS = { min: 1000, max: 5_000_000, def: 1_000_000 } as const;

/** How the charging of a call or SMS ended (chargingrec Result*). */
export const RESULTS: Record<string, { label: string; tone: Tone; text: string }> = {
  charged: {
    label: "Charged",
    tone: "ok",
    text: "The charging system granted credit and the call or SMS was charged to its end.",
  },
  unanswered: {
    label: "Unanswered",
    tone: "neutral",
    text: "Credit was reserved, but the call was never answered: nothing was used, the reservation was returned.",
  },
  out_of_credit: {
    label: "Out of credit",
    tone: "warn",
    text: "The credit ran out during the call (an update was refused, or the last grant was used up); the call was ended, or the caller warned.",
  },
  refused: {
    label: "Refused",
    tone: "err",
    text: "The charging system refused it at setup (a 4xxx or 5xxx Result-Code, or a grant of nothing): the call or SMS did not go through.",
  },
  uncharged: {
    label: "Uncharged",
    tone: "warn",
    text: "The charging system could not be reached at setup; the setup failure policy (continue) let it through without charging.",
  },
  rejected: {
    label: "Rejected",
    tone: "err",
    text: "The charging system could not be reached at setup; the setup failure policy (reject) refused the call or SMS.",
  },
  not_applicable: {
    label: "Not applicable",
    tone: "neutral",
    text: "The charging system answered 4011 (credit control not applicable): it went through without charging.",
  },
  lost_midcall: {
    label: "Lost mid-call",
    tone: "warn",
    text: "An update during the call got no usable answer; the mid-call failure policy decided whether the call went on uncharged or ended.",
  },
  unreachable: {
    label: "Unreachable",
    tone: "err",
    text: "CHF mode, the gateway's view: no CHF answered the setup. The S-CSCF's or SMSC's part of the record says what its policy did.",
  },
  expired: {
    label: "Expired",
    tone: "warn",
    text: "CHF mode: the gateway heard nothing about the session for too long, dropped it and released it on the CHF.",
  },
  released: {
    label: "Released",
    tone: "warn",
    text: "CHF mode: the gateway found the session past its idle limit when it started again, and released it on the CHF.",
  },
};

/** The failure policy applied (chargingrec Policy*). */
export const POLICIES: Record<string, string> = {
  setup_continue: "Setup failure policy: continue uncharged",
  setup_reject: "Setup failure policy: reject",
  midcall_continue: "Mid-call failure policy: continue uncharged",
  midcall_terminate: "Mid-call failure policy: end the call",
};

/** The legs (chargingrec Line.Dir). */
export const DIRECTIONS: Record<string, string> = {
  orig: "Originating: the subscriber called",
  term: "Terminating: the subscriber was called",
  fwd: "Forwarded: a call the subscriber forwarded",
  mo: "MO SMS: the subscriber sent it",
};

/** Every field of a record (and CSV column), with what it means. */
export const FIELDS: { key: string; label: string; text: string }[] = [
  { key: "id", label: "ID", text: "The record's number in EasyIMS." },
  { key: "kind", label: "Kind", text: "call: one call leg the S-CSCF charged. sms: one SMS a subscriber sent, charged by the SMSC as one event." },
  { key: "mode", label: "Mode", text: "ocs: Diameter Ro to an OCS. chf: through EasyIMS's gateway easyims-chfgw to a 5G CHF." },
  { key: "direction", label: "Direction", text: "orig: the subscriber called. term: the subscriber was called (terminating charging). fwd: a forwarded leg. mo: an SMS the subscriber sent." },
  { key: "subscriber", label: "Subscriber", text: "The identity charged: tel:+<MSISDN>, imsi:<IMSI> or a SIP URI." },
  { key: "other_party", label: "Other party", text: "Whom the subscriber called (orig, fwd), who called (term), or the SMS's recipient." },
  { key: "started_at", label: "Started", text: "When credit was first asked for: the call's setup, the SMS's submission." },
  { key: "answered_at", label: "Answered", text: "When the call was answered; empty if it never was." },
  { key: "ended_at", label: "Ended", text: "When the charging session ended." },
  { key: "duration_s", label: "Duration", text: "Seconds from answer to end; empty for an unanswered call or an SMS." },
  { key: "units", label: "Units", text: "What requested, granted and used count: seconds (calls) or messages (SMS)." },
  { key: "requested", label: "Requested", text: "Units asked for, all requests of the session together." },
  { key: "granted", label: "Granted", text: "Units the charging system granted, all answers together." },
  { key: "used", label: "Used", text: "Units reported as used: what the subscriber was charged for." },
  { key: "result", label: "Result", text: "How the charging ended; each result is explained under Results." },
  { key: "policy", label: "Failure policy", text: "The failure policy applied, when the charging system could not be reached: at setup (continue or reject) or mid-call (continue or end the call)." },
  { key: "rc_initial", label: "RC initial", text: "Result-Code of the first request (CCR-Initial, or the SMS's event request). Empty: none sent. -1: sent, no answer." },
  { key: "rc_update", label: "RC update", text: "Result-Code of the last CCR-Update. Empty: none sent. -1: sent, no answer." },
  { key: "rc_final", label: "RC final", text: "Result-Code of the CCR-Termination. Empty: none sent. -1: sent, no answer." },
  { key: "ccrs", label: "CCRs", text: "Credit-control requests sent for the call or SMS." },
  { key: "peer", label: "Peer", text: "The Diameter peer that answered: the OCS, or easyims-chfgw in CHF mode." },
  { key: "chf", label: "CHF", text: "CHF mode: the CHF's apiRoot that held the session." },
  { key: "resource", label: "CHF resource", text: "CHF mode: the charging data reference, the session's resource on the CHF." },
  { key: "reason", label: "Reason", text: "Why it ended as it did, when it was not simply charged." },
  { key: "session_id", label: "Session-Id", text: "The Ro Session-Id: the same in the S-CSCF's, the SMSC's and the gateway's logs and in a SIP trace's Diameter." },
  { key: "call_id", label: "Call-ID", text: "The call's SIP Call-ID, or the SMSC's message id." },
  { key: "sources", label: "Reported by", text: "Who reported the record: scscf (the S-CSCF), smsc (the built-in SMSC), chfgw (the CHF gateway). A CHF-mode call has two, merged by Session-Id." },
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
export function filterError(f: RecordFilter): string {
  if (f.from && !localMidnight(f.from)) return "From is not a date.";
  if (f.to && !localMidnight(f.to)) return "To is not a date.";
  if (f.from && f.to && f.to < f.from) return "To is before From.";
  if (f.subscriber.trim().length > 64) return "The subscriber search is at most 64 characters.";
  return "";
}

/**
 * recordQuery is the API query of a filter: blank fields left out, From
 * from midnight, To through the end of its day (both in the browser's time
 * zone).
 */
export function recordQuery(f: RecordFilter): RecordQuery {
  const q: RecordQuery = {};
  const sub = f.subscriber.trim();
  if (sub) q.subscriber = sub;
  if (f.from) q.from = localMidnight(f.from);
  if (f.to) q.to = localMidnight(f.to, 1);
  if (f.mode) q.mode = f.mode;
  if (f.result) q.result = f.result;
  if (f.kind) q.kind = f.kind;
  return q;
}

/** exportHref is the CSV export of the filtered records (all pages, newest first). */
export function exportHref(f: RecordFilter): string {
  const q = new URLSearchParams(recordQuery(f) as Record<string, string>).toString();
  return withBase("/api/v1/charging/records/export") + (q ? "?" + q : "");
}

/** rcLabel shows a Result-Code: none sent, no answer, or the code. */
export function rcLabel(rc: number): string {
  if (rc === 0) return "—";
  if (rc === -1) return "no answer";
  return String(rc);
}

/** usageLabel is the used units of a record: m:ss for a call, n SMS. */
export function usageLabel(r: Pick<ChargingRecord, "units" | "used">): string {
  if (r.units === "messages") return `${r.used} SMS`;
  const m = Math.floor(r.used / 60);
  const s = r.used % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}

/** durationLabel is the call's answered time as m:ss (h:mm:ss past an hour), "—" without one. */
export function durationLabel(s?: number): string {
  if (s === undefined || s === null || s < 0) return "—";
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = String(s % 60).padStart(2, "0");
  return h ? `${h}:${String(m).padStart(2, "0")}:${sec}` : `${m}:${sec}`;
}

/** retentionError says why retention settings can't be saved ("" when they can). */
export function retentionError(s: { retention_days: number; max_records: number }): string {
  const { retention_days: d, max_records: n } = s;
  if (!Number.isInteger(d) || d < RETENTION_DAYS.min || d > RETENTION_DAYS.max)
    return `Keep records between ${RETENTION_DAYS.min} and ${RETENTION_DAYS.max} days.`;
  if (!Number.isInteger(n) || n < MAX_RECORDS.min || n > MAX_RECORDS.max)
    return `Keep between ${MAX_RECORDS.min.toLocaleString("en-US")} and ${MAX_RECORDS.max.toLocaleString("en-US")} records.`;
  return "";
}
