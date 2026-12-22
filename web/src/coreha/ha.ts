// Pure helpers for the High availability page and the standby page: how the
// two nodes' status reads, so it is tested without a browser.

/** The status fields the helpers read (the API's HAStatus). */
export interface HAHealth {
  ok: boolean;
  failing?: string[];
  detail?: string;
}
/** What this node reads from its own OSPF database (the walk to the upstream router). */
export interface HARouting {
  known: boolean;
  attached: boolean;
  upstream: string;
  dr?: string;
  exclusive: boolean;
  peer_routed: boolean;
  peer_holds: boolean;
  peer_cost?: number;
  own_cost?: number;
  foreign?: string[];
  local?: string[];
  /** The pair's service addresses (the floating /32 set). */
  floating?: string[];
}
export interface HAAlert {
  key: string;
  level: string;
  text: string;
  since: string;
}
export interface HAWatchdog {
  feeding: boolean;
  starved?: string;
  softdog: string;
}
export interface HAPosition {
  mariadb: string;
  mongo: string;
}
export interface HAStatusLike {
  node: string;
  role: string;
  term: number;
  cost: number;
  data_term: number;
  served_term: number;
  maintenance: boolean;
  isolated: boolean;
  updated: string;
  routing: HARouting;
  health: HAHealth;
  position: HAPosition;
  eligible: boolean;
  not_eligible?: string;
  detail?: string;
  trigger?: string;
  confirmed_s?: number;
  action?: { kind: string; started: string; deadline: string; reason: string };
  watchdog: HAWatchdog;
  max_stall_s?: number;
  alerts?: HAAlert[];
  peer: {
    node: string;
    role: string;
    term: number;
    data_term: number;
    management: string;
    seen_link: string;
    seen_mgmt: string;
    bad_mac: boolean;
    lost: boolean;
    attached: boolean;
    eligible: boolean;
    caught_up: boolean;
    identity_ok: boolean;
    position: HAPosition;
    health: HAHealth;
  };
  last_transition: { from: string; to: string; at: string; reason: string };
}

/** About how long the standby needs to take over after a switchover. */
export const SWITCHOVER_SECONDS = 15;

export type Tone = "ok" | "warn" | "err" | "neutral" | "info";

/** The Go zero time: a field the controller never set. */
const isZeroTime = (ts?: string | null): boolean => !ts || new Date(ts).getFullYear() < 1971 || isNaN(new Date(ts).getTime());

/** ageSeconds is how long ago ts was (null when never). */
export function ageSeconds(ts: string | undefined | null, nowMs: number): number | null {
  if (isZeroTime(ts)) return null;
  return Math.max(0, Math.round((nowMs - new Date(ts as string).getTime()) / 1000));
}

/** ageText reads an age: "never", "2 s ago", "3 min ago", "2 h ago". */
export function ageText(ts: string | undefined | null, nowMs: number): string {
  const s = ageSeconds(ts, nowMs);
  if (s === null) return "never";
  if (s < 60) return `${s} s ago`;
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return `${Math.floor(s / 86400)} d ago`;
}

/**
 * snapshotNow is the moment to judge a status's heartbeats at: the status's
 * own time (updated) when it is recent, so a view polled every few seconds,
 * or passed through a cache on another host, does not read a healthy path
 * as late; the viewer's clock when the status is older than maxAgeMs (or
 * has no time), so a stale view still turns late and then down.
 */
export function snapshotNow(updated: string | undefined | null, nowMs: number, maxAgeMs = 15_000): number {
  if (isZeroTime(updated)) return nowMs;
  const at = new Date(updated as string).getTime();
  if (!Number.isFinite(at) || nowMs - at > maxAgeMs) return nowMs;
  return at;
}

/** heartbeatTone: a path is fine within 3 s, late within 10 s, otherwise down. */
export function heartbeatTone(ts: string | undefined | null, nowMs: number): Tone {
  const s = ageSeconds(ts, nowMs);
  if (s === null || s > 10) return "err";
  return s > 3 ? "warn" : "ok";
}

/** roleView words a role and picks its colour. */
export function roleView(role: string): { word: string; tone: Tone } {
  switch (role) {
    case "active":
      return { word: "Active", tone: "ok" };
    case "standby":
      return { word: "Standby", tone: "info" };
    case "promoting":
      return { word: "Promoting", tone: "warn" };
    case "demoting":
      return { word: "Demoting", tone: "warn" };
    case "fault":
      return { word: "Fault", tone: "err" };
    default:
      return { word: "Unknown", tone: "neutral" };
  }
}

/** healthText: "healthy", or what is failing. */
export function healthText(h: HAHealth): string {
  if (h.ok) return "healthy";
  const failing = (h.failing ?? []).join(", ");
  return [failing && `failing: ${failing}`, h.detail].filter(Boolean).join(" · ") || "not healthy";
}

/** positionText shows a replication position on one line. */
export function positionText(p: HAPosition, nowMs: number): string {
  const parts = [p.mariadb && `MariaDB ${p.mariadb}`];
  const m = ageSeconds(p.mongo, nowMs);
  if (m !== null) parts.push(`MongoDB optime ${new Date(p.mongo).toISOString().replace("T", " ").replace(/\.\d+Z$/, "Z")}`);
  return parts.filter(Boolean).join(" · ") || "—";
}

/**
 * replicationText compares this node's and the peer's positions: how far the
 * peer's MongoDB optime is behind, and whether the MariaDB positions match.
 */
export function replicationText(self: HAPosition, peer: HAPosition): string {
  const out: string[] = [];
  if (self.mariadb && peer.mariadb) out.push(self.mariadb === peer.mariadb ? "MariaDB in step" : "MariaDB positions differ");
  if (!isZeroTime(self.mongo) && !isZeroTime(peer.mongo)) {
    const lag = Math.abs(Math.round((new Date(self.mongo).getTime() - new Date(peer.mongo).getTime()) / 1000));
    out.push(lag === 0 ? "MongoDB in step" : `MongoDB ${lag} s apart`);
  }
  return out.join(" · ") || "no position yet";
}

/**
 * switchoverBlock is why Switch over is disabled (null: allowed). Allowed in
 * maintenance mode too (a planned switchover is maintenance work). The
 * controller decides in the end.
 */
export function switchoverBlock(s: HAStatusLike): string | null {
  if (s.role !== "active") return "Switch over from the active node.";
  if (s.peer.role !== "standby") return "The other node is not a standby.";
  if (!s.peer.health.ok) return "The standby is not healthy.";
  if (!s.peer.attached) return "The standby is not attached to the upstream router.";
  if (!s.peer.eligible) return "The standby cannot take over yet (not eligible: data, identity or routing).";
  return null;
}

/** routingText words this node's own OSPF reading. */
export function routingText(r: HARouting): { text: string; tone: Tone } {
  if (!r.known) return { text: "unknown (no fresh OSPF reading)", tone: "err" };
  if (!r.attached) return { text: `not attached to the upstream router ${r.upstream || "?"}`, tone: "err" };
  const dr = r.dr && r.dr !== r.upstream ? ` · DR ${r.dr} is not the upstream router` : "";
  return { text: `attached to ${r.upstream}${dr}`, tone: dr ? "warn" : "ok" };
}

/** holdersText says who announces the floating addresses, as this node reads it. */
export function holdersText(s: HAStatusLike): { text: string; tone: Tone } {
  const r = s.routing;
  if (!r.known) return { text: "unknown", tone: "neutral" };
  if (r.foreign && r.foreign.length > 0) return { text: `a router outside the pair: ${r.foreign.join(", ")}`, tone: "err" };
  const own = !!r.own_cost;
  if (own && r.peer_holds) return { text: "both nodes (the lower cost wins; the other gives way)", tone: "err" };
  if (own) return { text: `this node (cost ${r.own_cost})`, tone: "ok" };
  if (r.peer_holds) return { text: `the peer (cost ${r.peer_cost ?? "?"})`, tone: "ok" };
  return { text: "no node", tone: s.maintenance ? "warn" : "err" };
}

/** termText: "3 · floating cost 59997", or the standby cost. */
export function termText(term: number, cost: number): string {
  return cost > 0 && cost <= 60000 ? `${term} · floating cost ${cost}` : `${term} · not announcing`;
}

/** watchdogText words the watchdog feed and the softdog. */
export function watchdogText(w: HAWatchdog): { text: string; tone: Tone } {
  if (!w.feeding) return { text: `not fed: ${w.starved || "unknown"} (softdog ${w.softdog || "—"})`, tone: "err" };
  const tone: Tone = w.softdog === "armed" ? "ok" : "warn";
  return { text: `fed · softdog ${w.softdog || "—"}`, tone };
}

/** alertTone picks a colour for an alert level. */
export function alertTone(level: string): Tone {
  return level === "critical" ? "err" : "warn";
}

/** switchoverWarning is the confirmation text. */
export function switchoverWarning(seconds: number = SWITCHOVER_SECONDS): string {
  return `Every UE re-attaches; the standby takes over in about ${seconds} s.`;
}

/** transitionText: "standby → active, 3 min ago: reason". */
export function transitionText(t: HAStatusLike["last_transition"], nowMs: number): string {
  if (isZeroTime(t.at)) return "none since this node started";
  const what = t.from && t.to ? `${t.from} → ${t.to}` : t.to || t.from;
  return `${what}, ${ageText(t.at, nowMs)}${t.reason ? `: ${t.reason}` : ""}`;
}

/**
 * standbyAddress is the link to the active node's web UI: the peer's
 * management address on the port this page is served from (empty port: the
 * HTTPS default).
 */
export function standbyAddress(peer: string, port: string): string {
  if (!peer) return "";
  return `https://${peer}${port && port !== "443" ? `:${port}` : ""}/`;
}
