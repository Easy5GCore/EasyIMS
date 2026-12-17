// The built-in test phone (ADR-0037): wording and checks for the Test phone
// page, the Overview card and the Health card. The server decides what a run
// is; this turns its answers into words and checks the settings form.
import type { Schemas } from "@/lib/api";

export type TestPhoneStatus = Schemas["TestPhoneStatus"];
export type TestPhoneSettings = Schemas["TestPhoneSettings"];
export type TestPhoneRun = Schemas["TestPhoneRun"];
export type TestPhoneStep = Schemas["TestPhoneStep"];

/** Tone of the overall state. */
export function stateTone(state: string): "ok" | "err" | "warn" | "neutral" {
  switch (state) {
    case "ok":
      return "ok";
    case "failing":
      return "err";
    case "stale":
      return "warn";
    default:
      return "neutral";
  }
}

/** stateLabel is the badge text of the overall state. */
export function stateLabel(state: string): string {
  switch (state) {
    case "ok":
      return "Passing";
    case "failing":
      return "Failing";
    case "stale":
      return "Not running";
    case "never_run":
      return "No run yet";
    default:
      return "Off";
  }
}

/** ago says how long it is since a time, in words: "2 min ago". */
export function ago(iso: string | undefined | null, now = Date.now()): string {
  if (!iso) return "never";
  const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
  if (s < 90) return `${s} s ago`;
  if (s < 5400) return `${Math.round(s / 60)} min ago`;
  if (s < 172800) return `${Math.round(s / 3600)} h ago`;
  return `${Math.round(s / 86400)} days ago`;
}

/** headline is the one line the Overview card shows: "Test call OK 2 min ago". */
export function headline(st: TestPhoneStatus, now = Date.now()): string {
  switch (st.state) {
    case "ok":
      return `Test call OK ${ago(st.last?.finished_at, now)}`;
    case "failing":
      return `Test call failed ${ago(st.last?.finished_at, now)}: ${st.last?.failed_label ?? "a step"}`;
    case "stale":
      return `No test call since ${ago(st.last?.finished_at, now)}`;
    case "never_run":
      return "Test call not run yet";
    default:
      return "Test phone is off";
  }
}

/** ms shows a step's time: "84 ms", "1.2 s". */
export function ms(v: number): string {
  return v < 1000 ? `${v} ms` : `${(v / 1000).toFixed(1)} s`;
}

/** stepTone is the colour of a step. */
export function stepTone(s: string): "ok" | "err" | "neutral" {
  return s === "ok" ? "ok" : s === "failed" ? "err" : "neutral";
}

const msisdnRe = /^[1-9][0-9]{4,14}$/;
const ipv4Re = /^(25[0-5]|2[0-4]\d|1?\d?\d)(\.(25[0-5]|2[0-4]\d|1?\d?\d)){3}$/;

/** settingsError checks the form like the server does; "" when it is fine. */
export function settingsError(s: TestPhoneSettings): string {
  if (!Number.isInteger(s.interval_minutes) || s.interval_minutes < 1 || s.interval_minutes > 1440)
    return "The interval must be between 1 and 1440 minutes.";
  if (!Number.isInteger(s.retention_days) || s.retention_days < 1 || s.retention_days > 365)
    return "The history is kept for 1 to 365 days.";
  if (!msisdnRe.test(s.msisdn_a) || !msisdnRe.test(s.msisdn_b))
    return "The test lines' numbers must be 5 to 15 digits, without a leading 0 or +.";
  if (s.msisdn_a === s.msisdn_b) return "The two test lines need different numbers.";
  if (!ipv4Re.test(s.source_a) || !ipv4Re.test(s.source_b))
    return "The source addresses must be IPv4 addresses.";
  if (s.source_a === s.source_b) return "The two test lines need different source addresses.";
  return "";
}

/** firstFailed names the step that failed in a run, or undefined. */
export function firstFailed(r: TestPhoneRun): TestPhoneStep | undefined {
  return r.steps.find((x) => x.status === "failed");
}

/* ---------- Calls from a test line to a phone ---------- */

export type TestPhoneCall = Schemas["TestPhoneCall"];
export type TestPhoneCallRequest = Schemas["TestPhoneCallRequest"];
export type CallMediaStats = Schemas["CallMediaStats"];
export type CallCodec = Schemas["CallCodec"];

/** The limits the server checks (internal/testphone/outcall.go). */
export const callLimits = {
  durationMin: 5,
  durationMax: 600,
  durationDefault: 20,
  ringMin: 5,
  ringMax: 120,
  ringDefault: 45,
};

/**
 * subscriberSearchTerm turns what was typed in the subscriber search (an
 * IMPU such as sip:+15550001234@ims.example or tel:+15550001234, or a
 * number with spaces) into what the subscriber list matches: the user part,
 * without + and separators.
 */
export function subscriberSearchTerm(q: string): string {
  let s = q.trim();
  const m = /^(sips?|tel):/i.exec(s);
  if (m) s = s.slice(m[0].length);
  s = s.split(/[@;]/)[0];
  s = s.replace(/^\+/, "");
  if (/^[\d\s().-]+$/.test(s)) s = s.replace(/[\s().-]/g, "");
  return s;
}

/** dialledNumber reads a number the way the server does: digits, * and #, an optional +. */
function dialledNumber(s: string): string | undefined {
  const n = s.replace(/[\s().-]/g, "").replace(/^\+/, "");
  return /^[0-9*#]{2,32}$/.test(n) ? n : undefined;
}

/** callTargetError checks who to call like the server does; "" when it is fine. */
export function callTargetError(target: string, testLines: string[]): string {
  const t = target.trim();
  if (!t) return "Pick a subscriber or type a number or URI.";
  if (/^(sips?|tel):/i.test(t)) {
    if (t.length > 256 || /[\s<>"]/.test(t)) return "The URI has spaces or characters a SIP URI cannot have.";
    const user = t.slice(t.indexOf(":") + 1);
    if (!user || user.startsWith("@")) return "The URI has no user part.";
    if (testLines.includes(subscriberSearchTerm(t))) return "That is a test line: call a real phone.";
    return "";
  }
  if (/^urn:/i.test(t)) return "The test phone calls numbers and SIP or tel URIs only.";
  const n = dialledNumber(t);
  if (!n) return "Give a number (digits, * or #, an optional leading +) or a sip: or tel: URI.";
  if (testLines.includes(n))
    return "That is a test line: call a real phone (the scheduled run tests the lines with each other).";
  return "";
}

/** callRequestError checks the whole form; "" when it is fine. */
export function callRequestError(r: TestPhoneCallRequest, testLines: string[]): string {
  const t = callTargetError(r.target, testLines);
  if (t) return t;
  const d = r.duration_s ?? 0;
  const g = r.ring_s ?? 0;
  if (!Number.isInteger(d) || d < callLimits.durationMin || d > callLimits.durationMax)
    return `The call lasts ${callLimits.durationMin} to ${callLimits.durationMax} seconds.`;
  if (!Number.isInteger(g) || g < callLimits.ringMin || g > callLimits.ringMax)
    return `The test line waits ${callLimits.ringMin} to ${callLimits.ringMax} seconds for the answer.`;
  return "";
}

/** callStateLabel is the badge of a call. */
export function callStateLabel(c: Pick<TestPhoneCall, "state" | "ok" | "line">): string {
  switch (c.state) {
    case "starting":
      return "Starting";
    case "registering":
      return `Registering line ${c.line}`;
    case "calling":
      return "Calling";
    case "ringing":
      return "Ringing";
    case "answered":
      return "Connected";
    case "ending":
      return "Hanging up";
    default:
      return c.ok ? "Passed" : "Failed";
  }
}

/** callStateTone is the colour of a call's badge. */
export function callStateTone(c: Pick<TestPhoneCall, "state" | "ok">): "ok" | "err" | "info" | "accent" {
  if (c.state === "ended") return c.ok ? "ok" : "err";
  return c.state === "answered" ? "accent" : "info";
}

/** codecText names the codec: "AMR-WB 12.65 kbit/s, bandwidth-efficient (payload type 104)". */
export function codecText(c?: CallCodec | null): string {
  if (!c) return "not negotiated";
  const amr = c.name === "AMR" || c.name === "AMR-WB";
  const pack = amr ? (c.octet_align ? ", octet-aligned" : ", bandwidth-efficient") : "";
  return `${c.name} ${c.bitrate}${pack} (payload type ${c.payload_type})`;
}

/** lossText: "3 lost (1.2%)". */
export function lossText(s: Pick<CallMediaStats, "lost" | "loss_percent">): string {
  return `${s.lost} lost (${s.loss_percent.toFixed(1)}%)`;
}

/** firstPacketText says when the first packet from the phone came. */
export function firstPacketText(s: Pick<CallMediaStats, "first_packet_ms" | "packets">): string {
  if (!s.packets || s.first_packet_ms == null) return "none yet";
  if (s.first_packet_ms < 0) return "before the answer (early media)";
  return `${ms(s.first_packet_ms)} after the answer`;
}

/** hangupText says who ended a call. */
export function hangupText(c: Pick<TestPhoneCall, "hangup_by" | "hangup_user">): string {
  switch (c.hangup_by) {
    case "timer":
      return "the test line, when the time was up";
    case "user":
      return `${c.hangup_user || "a user"}, with Hang up`;
    case "callee":
      return "the callee";
    case "error":
      return "stopped by EasyIMS";
    default:
      return "";
  }
}

/** runKindLabel is what the run list says a run was. */
export function runKindLabel(r: Pick<TestPhoneRun, "kind" | "target" | "target_hidden">): string {
  if (r.kind !== "call") return "Self-test A ↔ B";
  if (r.target_hidden) return "Call to a phone";
  return `Call to ${r.target}`;
}
