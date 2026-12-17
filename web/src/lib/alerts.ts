// Alerts (docs/decisions/alerts-notifications.md): wording and checks for the Alerts page. The server
// decides what fires; this turns its answers into words and checks the
// channel form before it is sent.
import type { Schemas } from "@/lib/api";

export type AlertChannel = Schemas["AlertChannel"];
export type AlertChannelInput = Schemas["AlertChannelInput"];
export type AlertRule = Schemas["AlertRule"];
export type AlertDelivery = Schemas["Delivery"];
export type ActiveAlert = Schemas["ActiveAlert"];

export const CHANNEL_KINDS = ["email", "webhook", "slack", "ntfy", "telegram"] as const;
export type ChannelKind = (typeof CHANNEL_KINDS)[number];

const kindLabels: Record<string, string> = {
  email: "Email (SMTP)",
  webhook: "Webhook (JSON)",
  slack: "Slack",
  ntfy: "ntfy",
  telegram: "Telegram",
};

export function kindLabel(kind: string): string {
  return kindLabels[kind] ?? kind;
}

/** secretLabel names what a channel's write-only secret is. */
export function secretLabel(kind: string): string {
  switch (kind) {
    case "email":
      return "SMTP password";
    case "webhook":
      return "Webhook URL";
    case "slack":
      return "Slack incoming webhook URL";
    case "ntfy":
      return "Access token (optional)";
    case "telegram":
      return "Bot token";
    default:
      return "Secret";
  }
}

/** newChannel is an empty form for a kind. */
export function newChannel(kind: ChannelKind): AlertChannelInput {
  const base = { id: "", name: "", type: kind, enabled: true, secret: "" } as AlertChannelInput;
  if (kind === "email") return { ...base, security: "starttls", port: 587, to: [], host: "", from: "", username: "" };
  if (kind === "ntfy") return { ...base, server: "https://ntfy.sh", topic: "" };
  if (kind === "telegram") return { ...base, chat_id: "" };
  return base;
}

/** inputFrom turns a stored channel into an editable form (secret empty = keep). */
export function inputFrom(c: AlertChannel): AlertChannelInput {
  const { secret_set: _set, ...rest } = c;
  void _set;
  return { ...rest, secret: "" } as AlertChannelInput;
}

/** securityPort is the usual SMTP port of a security mode. */
export function securityPort(sec: string): number {
  return sec === "tls" ? 465 : sec === "none" ? 25 : 587;
}

/** channelError checks the form like the server does; "" when it passes. */
export function channelError(c: AlertChannelInput, hadSecret: boolean): string {
  if (!c.name.trim()) return "Give the channel a name.";
  const secret = (c.secret ?? "").trim();
  const have = secret !== "" || hadSecret;
  switch (c.type) {
    case "email":
      if (!c.host?.trim()) return "Enter the SMTP server.";
      if (!c.from?.includes("@")) return "Enter the sender address.";
      if (!c.to || c.to.length === 0 || c.to.some((t) => !t.includes("@"))) return "Enter at least one recipient address.";
      if (c.username && !have) return "Enter the SMTP password.";
      return "";
    case "webhook":
    case "slack":
      if (!have) return "Enter the webhook URL.";
      if (secret && !/^https?:\/\/\S+$/.test(secret)) return "The webhook URL must start with http:// or https://.";
      return "";
    case "ntfy":
      if (!/^[A-Za-z0-9_-]{1,64}$/.test(c.topic ?? "")) return "The ntfy topic may contain letters, digits, - and _.";
      return "";
    case "telegram":
      if (!/^(-?\d{1,20}|@\w{3,64})$/.test(c.chat_id ?? "")) return "The chat ID is a number (negative for groups) or @channelname.";
      if (!have) return "Enter the bot token.";
      return "";
    default:
      return "Choose a channel type.";
  }
}

/** channelSummary is the one-line description of where a channel sends. */
export function channelSummary(c: AlertChannel): string {
  switch (c.type) {
    case "email":
      return `${(c.to ?? []).join(", ")} via ${c.host}:${c.port || securityPort(c.security ?? "starttls")} (${c.security})`;
    case "ntfy":
      return `${c.server || "https://ntfy.sh"}/${c.topic}`;
    case "telegram":
      return `chat ${c.chat_id}`;
    case "slack":
      return "Slack incoming webhook";
    default:
      return "JSON POST to the stored URL";
  }
}

export function severityTone(sev: string): "err" | "warn" | "info" | "neutral" {
  return sev === "critical" ? "err" : sev === "warning" ? "warn" : sev === "info" ? "info" : "neutral";
}

const stateLabels: Record<string, string> = {
  firing: "Firing",
  reminder: "Reminder",
  resolved: "Resolved",
  event: "Event",
  test: "Test",
};

export function stateLabel(state: string): string {
  return stateLabels[state] ?? state;
}

export function stateTone(state: string): "err" | "warn" | "ok" | "info" | "neutral" {
  switch (state) {
    case "firing":
      return "err";
    case "reminder":
      return "warn";
    case "resolved":
      return "ok";
    case "event":
      return "warn";
    default:
      return "neutral";
  }
}

/** ruleError checks a rule's numbers like the server does; "" when they pass. */
export function ruleError(r: AlertRule): string {
  if (r.hold_minutes < 0 || r.repeat_minutes < 0) return "Minutes can't be negative.";
  if (r.id === "registered_drop") {
    if (!r.threshold || r.threshold < 1 || r.threshold > 100) return "The drop is 1 to 100 percent.";
    if (!r.window_minutes || r.window_minutes < 5) return "Compare with at least the last 5 minutes.";
  }
  if (r.id === "crash_loop") {
    if (!r.threshold || r.threshold < 1) return "Enter the number of crashes (at least 1).";
    if (!r.window_minutes || r.window_minutes < 1) return "Enter the minutes the crashes are counted over.";
  }
  return "";
}

/** ruleSummary says in words what a rule's settings do. */
export function ruleSummary(r: AlertRule): string {
  if (!r.enabled) return "Off";
  if (r.event) return `One ${r.severity} message per occurrence`;
  const hold = r.hold_minutes > 0 ? `after ${r.hold_minutes} min` : "at once";
  const rep = r.repeat_minutes > 0 ? `, reminder every ${r.repeat_minutes} min` : ", no reminders";
  return `${r.severity}, ${hold}${rep}${r.notify_resolved ? ", resolved message" : ""}`;
}

/** sameRules is true when two rule lists have the same settings. */
export function sameRules(a: AlertRule[], b: AlertRule[]): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}
