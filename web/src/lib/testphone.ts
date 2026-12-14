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
