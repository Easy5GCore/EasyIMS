// One color scheme for the trace page: the ladder arrows, the message panel
// and the logs all classify through these functions, so a 401 or a
// REGISTER reads the same everywhere. Each class also has a short text tag
// so color is never the only signal.
import type { Severity } from "./types.ts";

/** SIP request families (requests are colored by family). */
export type Family =
  | "register"
  | "call"
  | "dialog"
  | "keepalive"
  | "message"
  | "subscription"
  | "other";

const familyOf: Record<string, Family> = {
  REGISTER: "register",
  INVITE: "call",
  ACK: "call",
  CANCEL: "call",
  PRACK: "call",
  UPDATE: "call",
  BYE: "dialog",
  INFO: "dialog",
  REFER: "dialog",
  OPTIONS: "keepalive",
  MESSAGE: "message",
  SUBSCRIBE: "subscription",
  NOTIFY: "subscription",
  PUBLISH: "subscription",
};

export function methodFamily(method: string): Family {
  return familyOf[method.toUpperCase()] ?? "other";
}

export const families: Record<
  Family,
  { label: string; tag: string; text: string; bg: string; weight: string }
> = {
  register: {
    label: "Registration",
    tag: "REG",
    text: "text-violet",
    bg: "bg-violet-soft",
    weight: "font-semibold",
  },
  call: {
    label: "Call setup",
    tag: "CALL",
    text: "text-fg",
    bg: "bg-neutral-soft",
    weight: "font-semibold",
  },
  dialog: {
    label: "In-dialog",
    tag: "DLG",
    text: "text-fg-muted",
    bg: "bg-neutral-soft",
    weight: "font-semibold",
  },
  keepalive: {
    label: "Keepalive",
    tag: "KA",
    text: "text-fg-subtle",
    bg: "bg-neutral-soft",
    weight: "font-normal",
  },
  message: {
    label: "Messaging",
    tag: "MSG",
    text: "text-pink",
    bg: "bg-pink-soft",
    weight: "font-semibold",
  },
  subscription: {
    label: "Subscription",
    tag: "SUB",
    text: "text-accent",
    bg: "bg-accent-soft",
    weight: "font-semibold",
  },
  other: {
    label: "Other",
    tag: "REQ",
    text: "text-fg",
    bg: "bg-neutral-soft",
    weight: "font-semibold",
  },
};

/** SIP response classes (responses are colored by outcome). */
export type StatusClass =
  "provisional" | "success" | "redirect" | "challenge" | "failure";

export function statusClass(code: number): StatusClass {
  if (code < 200) return "provisional";
  if (code < 300) return "success";
  if (code < 400) return "redirect";
  if (code === 401 || code === 407) return "challenge";
  return "failure";
}

export const statusClasses: Record<
  StatusClass,
  { label: string; tag: string; text: string; bg: string; severity: Severity }
> = {
  provisional: {
    label: "Provisional",
    tag: "1xx",
    text: "text-fg-subtle",
    bg: "bg-neutral-soft",
    severity: "muted",
  },
  success: {
    label: "Success",
    tag: "2xx",
    text: "text-ok",
    bg: "bg-ok-soft",
    severity: "ok",
  },
  redirect: {
    label: "Redirect",
    tag: "3xx",
    text: "text-accent",
    bg: "bg-accent-soft",
    severity: "info",
  },
  challenge: {
    label: "Auth challenge, expected",
    tag: "AUTH",
    text: "text-warn",
    bg: "bg-warn-soft",
    severity: "warn",
  },
  failure: {
    label: "Failure (4xx–6xx)",
    tag: "FAIL",
    text: "text-err",
    bg: "bg-err-soft",
    severity: "error",
  },
};

/** Diameter result: 1xxx/2xxx fine, anything else a failure. */
export function diameterOk(code: number) {
  return code === 0 || (code >= 1000 && code < 3000);
}

export const diameterStyle = {
  label: "Diameter (Cx, Rx, Sh)",
  tag: "DIA",
  text: "text-info",
  bg: "bg-info-soft",
};

export const n5Style = {
  label: "N5 HTTP (PCF)",
  tag: "N5",
  text: "text-info",
  bg: "bg-info-soft",
};

/** What the ladder and panel need to draw one message. */
export interface MessageLook {
  /** Tailwind text color class; the SVG strokes use currentColor. */
  text: string;
  bg: string;
  tag: string;
  /** Long label for the legend and screen readers. */
  label: string;
  weight: string;
  severity: Severity;
  dashed: boolean;
}

export function messageLook(m: {
  proto: string;
  method: string;
  is_request: boolean;
  status: number;
  error?: boolean;
}): MessageLook {
  if (m.proto === "diameter") {
    const bad = !m.is_request && !diameterOk(m.status);
    return {
      text: bad ? "text-err" : diameterStyle.text,
      bg: bad ? "bg-err-soft" : diameterStyle.bg,
      tag: bad ? "DIA!" : diameterStyle.tag,
      label: bad ? "Diameter error" : diameterStyle.label,
      weight: m.is_request ? "font-semibold" : "font-normal",
      severity: bad ? "error" : "info",
      dashed: true,
    };
  }
  if (m.proto === "n5") {
    // The server decides what an N5 failure is (a 404 to a delete is fine).
    const bad =
      !m.is_request && (m.error ?? (m.status < 200 || m.status >= 300));
    return {
      text: bad ? "text-err" : n5Style.text,
      bg: bad ? "bg-err-soft" : n5Style.bg,
      tag: bad ? "N5!" : n5Style.tag,
      label: bad ? "N5 error" : n5Style.label,
      weight: m.is_request ? "font-semibold" : "font-normal",
      severity: bad ? "error" : "info",
      dashed: true,
    };
  }
  if (m.is_request) {
    const f = families[methodFamily(m.method)];
    return {
      text: f.text,
      bg: f.bg,
      tag: f.tag,
      label: f.label + " request",
      weight: f.weight,
      severity: methodFamily(m.method) === "keepalive" ? "muted" : "info",
      dashed: false,
    };
  }
  // A keepalive's answer stays muted unless it failed.
  const sc = statusClass(m.status);
  const ka = methodFamily(m.method) === "keepalive" && sc === "success";
  const s = statusClasses[sc];
  return {
    text: ka ? "text-fg-subtle" : s.text,
    bg: s.bg,
    tag: s.tag,
    label: s.label,
    weight: "font-normal",
    severity: ka ? "muted" : s.severity,
    dashed: false,
  };
}

/** Log levels as Kamailio prints them (dprint.c), plus syslog names. */
export type Level = "error" | "warn" | "notice" | "info" | "debug";

export function levelOf(name: string): Level | undefined {
  switch (name.toUpperCase()) {
    case "ALERT":
    case "BUG":
    case "CRITICAL":
    case "CRIT":
    case "ERROR":
    case "ERR":
    case "EMERG":
      return "error";
    case "WARNING":
    case "WARN":
      return "warn";
    case "NOTICE":
      return "notice";
    case "INFO":
      return "info";
    case "DEBUG":
    case "DBG":
      return "debug";
  }
  return undefined;
}

/** journald priority (0 emerg … 7 debug) to a level. */
export function levelOfPriority(p: number): Level {
  if (p <= 3) return "error";
  if (p === 4) return "warn";
  if (p === 5) return "notice";
  if (p === 6) return "info";
  return "debug";
}

export const levels: Record<
  Level,
  { text: string; line: string; tag: string; severity: Severity }
> = {
  error: { text: "text-err", line: "text-err", tag: "ERR", severity: "error" },
  warn: { text: "text-warn", line: "text-warn", tag: "WARN", severity: "warn" },
  notice: { text: "text-fg", line: "text-fg", tag: "NOTE", severity: "info" },
  info: {
    text: "text-fg-muted",
    line: "text-fg",
    tag: "INFO",
    severity: "info",
  },
  debug: {
    text: "text-fg-subtle",
    line: "text-fg-subtle",
    tag: "DBG",
    severity: "muted",
  },
};

export const severities: Record<
  Severity,
  { text: string; bg: string; label: string }
> = {
  ok: { text: "text-ok", bg: "bg-ok-soft", label: "Success" },
  info: { text: "text-info", bg: "bg-info-soft", label: "Normal step" },
  muted: { text: "text-fg-subtle", bg: "bg-neutral-soft", label: "Routine" },
  warn: { text: "text-warn", bg: "bg-warn-soft", label: "Worth a look" },
  error: { text: "text-err", bg: "bg-err-soft", label: "Problem" },
};

/** Token classes for tokenized SIP, SDP, Diameter and log text. */
export const tokenClass = {
  ts: "text-fg-subtle",
  pid: "text-fg-subtle",
  node: "text-accent",
  module: "text-info",
  file: "text-fg-subtle",
  fn: "text-accent",
  callid: "text-fg underline decoration-dotted underline-offset-2",
  route: "text-violet",
  addr: "text-info",
  uri: "text-accent",
  header: "text-accent font-semibold",
  param: "text-fg-muted",
  value: "text-fg",
  punct: "text-fg-subtle",
  number: "text-fg",
  quoted: "text-ok",
  masked: "text-warn",
  sdp: "text-info",
} as const;
