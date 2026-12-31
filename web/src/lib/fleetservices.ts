// Fleet services and the "Test a Call" card (EasyCore-MMTel v0.1.2): the
// views of the fleet read, the call states of the dry run, and how a result
// and the compiled view's counts read on screen. Pure, so it is tested.

export type FleetView = "cfu" | "forwarding" | "unsupported";

export const fleetViews: { value: FleetView; label: string; hint: string }[] = [
  { value: "cfu", label: "CFU On", hint: "Subscribers whose unconditional forwarding is on: every call to them is forwarded." },
  {
    value: "forwarding",
    label: "Forwards To",
    hint: "Subscribers with any active forward (always, busy, no answer, not reachable, not registered) to the number you type.",
  },
  {
    value: "unsupported",
    label: "Unsupported Rules",
    hint: "Subscribers with rules that have a condition the TAS cannot evaluate.",
  },
];

export const callStates: { value: string; label: string; hint: string }[] = [
  { value: "idle", label: "Idle", hint: "Registered and free: the call rings." },
  { value: "busy", label: "Busy", hint: "Registered, the line is busy: forward-on-busy applies." },
  { value: "no-answer", label: "No Answer", hint: "Registered and ringing without an answer: forward-on-no-answer applies." },
  { value: "not-reachable", label: "Not Reachable", hint: "Registered, but the network cannot reach the phone: forward-on-not-reachable applies." },
  { value: "unregistered", label: "Not Registered", hint: "Not registered (off, no coverage): forward-on-not-registered applies." },
];

export const callCases: { value: string; label: string }[] = [
  { value: "term", label: "Call To The Subscriber" },
  { value: "orig", label: "Call From The Subscriber" },
];

type Divert = { on: boolean; target: string };
type FleetRowLike = {
  cfu: Divert;
  cfb: Divert;
  cfnry: Divert;
  cfnrc: Divert;
  cfnl: Divert;
};

const slots: { key: keyof FleetRowLike; label: string }[] = [
  { key: "cfu", label: "Always" },
  { key: "cfb", label: "Busy" },
  { key: "cfnry", label: "No Answer" },
  { key: "cfnrc", label: "Not Reachable" },
  { key: "cfnl", label: "Not Registered" },
];

/** forwardsOf lists the active forwards of a row as "Always: tel:+1...". */
export function forwardsOf(r: FleetRowLike): string[] {
  return slots.filter((s) => r[s.key].on && r[s.key].target).map((s) => `${s.label}: ${r[s.key].target}`);
}

export type Tone = "ok" | "warn" | "err" | "info" | "neutral";

type OutcomeLike = { action: string; code?: number; reason?: string; service?: string; target?: string };

/** outcomeLabel says what the call does, in one line. */
export function outcomeLabel(o: OutcomeLike): string {
  switch (o.action) {
    case "continue":
      return "Rings The Called Party";
    case "reject":
      return `Refused${o.code ? ` (${o.code}${o.reason ? ` ${o.reason}` : ""})` : ""}`;
    case "divert":
      return "Forwarded";
    case "voicemail":
      return "Goes To Voicemail";
    case "feature":
      return "Dialled Feature Code";
    case "conference":
      return "Joins A Conference";
    default:
      return o.action;
  }
}

/** outcomeTone: a call that goes through is green, one that is refused is red. */
export function outcomeTone(o: OutcomeLike): Tone {
  if (o.action === "continue") return "ok";
  if (o.action === "reject") return "err";
  return "info";
}

/** ruleChip splits a matched rule "service/rule-id" into its parts. */
export function ruleChip(m: string): { service: string; rule: string } {
  const i = m.indexOf("/");
  return i < 0 ? { service: m, rule: "" } : { service: m.slice(0, i), rule: m.slice(i + 1) };
}

type CountsLike = { documents: number; current: number; stale: number; missing: number };

/** compiledNeedsRebuild: some documents have no current compiled row. */
export function compiledNeedsRebuild(c: CountsLike | undefined): boolean {
  return !!c && c.stale + c.missing > 0;
}

/** compiledSummary reads the counts on the banner. */
export function compiledSummary(c: CountsLike): string {
  const parts = [`Documents: ${c.documents}`, `Current: ${c.current}`];
  if (c.stale) parts.push(`Stale: ${c.stale}`);
  if (c.missing) parts.push(`Missing: ${c.missing}`);
  return parts.join(", ");
}
