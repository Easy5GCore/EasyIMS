// The Charging page's pure logic (ADR-0031): the editable copy of the
// settings, the PUT body (secrets only when entered), the peer and apiRoot
// limits, which scope switches can be used, and the tones of the status,
// probe and checklist. Mirrors internal/ims/charging.go; tested by npm test.
import type { Schemas } from "./api";

export type Charging = Schemas["Charging"];
export type ChargingState = Schemas["ChargingState"];
export type OCSPeer = Schemas["OCSPeer"];
export type ChargingCheck = Schemas["ChargingCheck"];
export type ChargingProbeResult = Schemas["ChargingProbeResult"];
export type ChargingCounter = Schemas["ChargingCounter"];

export type Tone = "ok" | "warn" | "err" | "info" | "neutral";

/** The OCS and a backup; the CHF and a backup (maxItems in the API). */
export const MAX_PEERS = 2;
export const MAX_API_ROOTS = 2;

/**
 * fromServer is the editable copy of the saved settings: without $schema,
 * and with the write-only secrets empty (the server never returns them;
 * has_client_secret and has_password say whether one is stored).
 */
export function fromServer(c: Charging): Charging {
  const { $schema: _s, ...rest } = structuredClone(c) as Charging & {
    $schema?: string;
  };
  delete rest.chf.oauth2.client_secret;
  delete rest.sigscale.password;
  return rest;
}

/**
 * toBody is what PUT /charging gets: a secret goes only when one was
 * entered (an empty one keeps the stored secret), the has_* flags never
 * (the server sets them), and the lists are trimmed of blank entries.
 */
export function toBody(c: Charging): Charging {
  const b = structuredClone(c) as Charging & { $schema?: string };
  delete b.$schema;
  const o = b.chf.oauth2;
  if (!o.client_secret) delete o.client_secret;
  delete o.has_client_secret;
  if (!b.sigscale.password) delete b.sigscale.password;
  delete b.sigscale.has_password;
  b.chf.api_roots = b.chf.api_roots.map((r) => r.trim()).filter(Boolean);
  b.scope.exempt = b.scope.exempt.map((e) => e.trim()).filter(Boolean);
  return b;
}

/** canon compares the editable copy with the saved one (unsaved changes). */
export const canon = (c: Charging) => JSON.stringify(toBody(c));

/** canAddPeer: the OCS and one backup at most. */
export const canAddPeer = (c: Charging) => c.ocs.peers.length < MAX_PEERS;

/** canAddRoot: the CHF and one backup at most. */
export const canAddRoot = (c: Charging) =>
  c.chf.api_roots.length < MAX_API_ROOTS;

/** newPeer is a blank OCS peer with the server's defaults for position i. */
export function newPeer(i: number): OCSPeer {
  return { host: "", ip: "", port: 3868, transport: "tcp", metric: 10 * (i + 1) };
}

/** addPeer adds a blank peer, unless the list is full. */
export function addPeer(c: Charging): Charging {
  if (!canAddPeer(c)) return c;
  const n = structuredClone(c);
  n.ocs.peers.push(newPeer(n.ocs.peers.length));
  return n;
}

/** addRoot adds a blank apiRoot, unless the list is full. */
export function addRoot(c: Charging): Charging {
  if (!canAddRoot(c)) return c;
  const n = structuredClone(c);
  n.chf.api_roots.push("");
  return n;
}

export interface ScopeOption {
  key: "originating" | "terminating" | "forwarding" | "conference" | "sms";
  /** Why the switch can't be used, when it can't. */
  unavailable?: string;
}

/**
 * scopeOptions says which scope switches depend on another feature that is
 * off: forwarded legs need MMTel, conference dial-outs need MMTel
 * conferences, SMS needs the built-in SMSC.
 */
export function scopeOptions(s: Pick<ChargingState, "forwarding_available" | "conference_available" | "sms_available">): ScopeOption[] {
  return [
    { key: "originating" },
    { key: "terminating" },
    {
      key: "forwarding",
      unavailable: s.forwarding_available
        ? undefined
        : "Needs MMTel services: without the TAS, calls aren't forwarded by the IMS.",
    },
    {
      key: "conference",
      unavailable: s.conference_available
        ? undefined
        : "Needs MMTel conferences: turn them on on the MMTel services page.",
    },
    {
      key: "sms",
      unavailable: s.sms_available
        ? undefined
        : "Needs the built-in SMSC: turn it on on the SMS page.",
    },
  ];
}

/**
 * modeFields says which groups of settings apply to the chosen charging
 * server: Diameter peers for an OCS, the CHF and the gateway for a CHF.
 */
export function modeFields(mode: Charging["mode"]) {
  return { ocs: mode === "ocs", chf: mode === "chf", probe: mode === "ocs" };
}

/**
 * chfTimeoutProblem repeats the server's check that two CHF attempts fit
 * in the S-CSCF's wait for an answer (Tx); undefined when they do or in
 * OCS mode.
 */
export function chfTimeoutProblem(c: Charging): string | undefined {
  if (c.mode !== "chf") return undefined;
  if (2 * c.chf.timeout_ms < c.timers.tx_secs * 1000) return undefined;
  return `Two CHF attempts (2 × ${c.chf.timeout_ms} ms) don't fit in the S-CSCF's wait for an answer (Tx ${c.timers.tx_secs} s): lower the CHF timeout or raise Tx.`;
}

/** chargedSummary says in one sentence what the settings charge. */
export function chargedSummary(c: Charging, s: Pick<ChargingState, "forwarding_available" | "conference_available" | "sms_available">): string {
  if (!c.enabled) return "Online charging is off: nothing is charged.";
  const sc = c.scope;
  const parts: string[] = [];
  if (sc.originating) parts.push("calls subscribers make");
  if (sc.terminating) parts.push("calls they receive");
  if (sc.forwarding && s.forwarding_available) parts.push("forwarded legs (to the subscriber who forwards)");
  if (sc.conference && s.conference_available) parts.push("conference dial-outs (to the conference's creator)");
  if (sc.sms && s.sms_available) parts.push("SMS they send");
  if (!parts.length) return "Nothing is charged: turn on calls or SMS.";
  const list =
    parts.length === 1
      ? parts[0]
      : `${parts.slice(0, -1).join(", ")} and ${parts[parts.length - 1]}`;
  return `Charged: ${list}. Emergency calls and the emergency routing test number never are.`;
}

/**
 * probeTone colours one probe result: refused or unreachable is red;
 * accepted but with an identity or realm the settings must take ("set the
 * ... to ...") is amber.
 */
export function probeTone(r: Pick<ChargingProbeResult, "ok" | "connected" | "message">): Tone {
  if (!r.connected || !r.ok) return "err";
  return /: set the /.test(r.message) ? "warn" : "ok";
}

/** checkTone and checkLabel show a checklist item's state. */
export const checkTone: Record<ChargingCheck["state"], Tone> = {
  ok: "ok",
  todo: "err",
  warn: "warn",
  manual: "info",
  skipped: "neutral",
};
export const checkLabel: Record<ChargingCheck["state"], string> = {
  ok: "Done",
  todo: "To do",
  warn: "Check",
  manual: "Check by hand",
  skipped: "Not needed",
};

/** counterWarn: the counter means calls or SMS went uncharged or were refused. */
export const counterWarn = (k: Pick<ChargingCounter, "tone" | "value">) =>
  k.tone === "warn" && k.value > 0;

/** peerStateTone colours a Diameter client's connection to a peer. */
export function peerStateTone(up: boolean, state: string): Tone {
  if (up) return "ok";
  return /^wait|connecting/i.test(state) ? "warn" : "err";
}

const exemptRe = /^(\+?[0-9]{1,20}|[*#][0-9*#]{1,20})$/;

/** exemptError checks one extra exempt number like the server does. */
export function exemptError(v: string): string | undefined {
  const n = v.replace(/\s+/g, "");
  return exemptRe.test(n)
    ? undefined
    : "Digits, optionally after + or a leading * or #";
}
