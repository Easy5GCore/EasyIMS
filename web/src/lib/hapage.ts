// Pure helpers for the High availability page (Overview, Settings, Actions,
// Pairing, History) and the standby page: what the pair's state means, the
// pairing wizards' checks, and the explanation of every field. No React, so
// `npm test` runs them with node --test. Generic over the product: EasyIMS
// gets the same page (its own words go through `product`).
import { ageSeconds, ageText, ageTitle, healthText, heartbeatTone, type HAStatusLike, type Tone } from "./ha.ts";

/* ------------------------------------------------------------ tabs */

export type HATab = "overview" | "settings" | "actions" | "pairing" | "history";

export const HA_TAB_LABELS: Record<HATab, string> = {
  overview: "Overview",
  settings: "Settings",
  actions: "Actions",
  pairing: "Pairing",
  history: "Events",
};

/**
 * haTabs lists the tabs a node shows: a single node has nothing to set or act
 * on yet (Overview says so and Pairing makes the pair); a paired node shows
 * all five.
 */
export function haTabs(paired: boolean): HATab[] {
  return paired ? ["overview", "actions", "pairing", "settings", "history"] : ["overview", "pairing", "history"];
}

const TABS: HATab[] = ["overview", "settings", "actions", "pairing", "history"];

/** validateHASearch keeps a known tab from the address (?tab=). */
export function validateHASearch(s: Record<string, unknown>): { tab?: HATab } {
  return typeof s.tab === "string" && (TABS as string[]).includes(s.tab) ? { tab: s.tab as HATab } : {};
}

/* ------------------------------------------------------------ takeover */

/**
 * takeoverView answers "could the standby take over now, and if not, why",
 * from either node's status: on the active node from the peer's heartbeat, on
 * a standby from its own eligibility. Maintenance mode is a reason too: it
 * stops automatic takeovers (a planned switchover still works).
 */
export function takeoverView(s: HAStatusLike, nowMs: number): { ok: boolean; text: string; reasons: string[] } {
  const reasons: string[] = [];
  if (s.role === "active") {
    const p = s.peer;
    const linkAge = ageSeconds(p.seen_link, nowMs);
    const mgmtAge = ageSeconds(p.seen_mgmt, nowMs);
    const heard = (linkAge !== null && linkAge <= 10) || (mgmtAge !== null && mgmtAge <= 10);
    if (!heard || p.lost) reasons.push("the standby is not heard on either heartbeat path");
    else {
      if (p.role !== "standby") reasons.push(`the other node is ${p.role || "in no role"}, not standby`);
      if (!p.health.ok) reasons.push("the standby is not healthy");
      if (!p.attached) reasons.push("the standby is not attached to the upstream router");
      if (!p.identity_ok) reasons.push("the pair settings differ between the nodes (identity)");
      if (!p.caught_up) reasons.push("the standby's data is behind");
      if (!p.eligible && reasons.length === 0) reasons.push("the standby reports it is not eligible");
    }
  } else if (s.role === "standby" || s.role === "fault") {
    if (!s.eligible) reasons.push(s.not_eligible || "this node is not eligible");
    if (s.role === "fault" && !reasons.some((r) => /fault/i.test(r))) reasons.push("this node is in FAULT");
  } else {
    reasons.push(`this node is ${s.role || "in no known role"}`);
  }
  if (s.maintenance) reasons.push("maintenance mode is on: no automatic takeover (a planned switchover still works)");
  const ok = reasons.length === 0;
  const who = s.role === "active" ? "The standby" : "This node";
  return { ok, text: ok ? `${who} can take over now.` : `${who} cannot take over now.`, reasons };
}

/**
 * peerSilentNow: no valid heartbeat from the peer on either path within 10 s
 * (never heard counts as silent), as dissolving and replacing require.
 */
export function peerSilentNow(s: HAStatusLike, nowMs: number): boolean {
  const heard = (ts: string) => {
    const a = ageSeconds(ts, nowMs);
    return a !== null && a <= 10;
  };
  return !heard(s.peer.seen_link) && !heard(s.peer.seen_mgmt);
}

/* ------------------------------------------------------------ picture */

export type Holder = "self" | "peer" | "both" | "none" | "foreign";

export interface PairPicture {
  upstream: string;
  dr?: string;
  self: { id: string; role: string; attached: boolean; cost?: number };
  peer: { id: string; role: string; attached: boolean; routed: boolean; cost?: number };
  holder: Holder;
  addresses: string[];
  foreign: string[];
  known: boolean;
}

/**
 * pairPicture is the Overview's drawing: the upstream router, the two nodes
 * and the service addresses with the node that announces them, as this
 * node's OSPF reading has it.
 */
export function pairPicture(s: HAStatusLike): PairPicture {
  const r = s.routing ?? { known: false, attached: false, upstream: "", exclusive: false, peer_routed: false, peer_holds: false };
  const own = !!r.own_cost;
  let holder: Holder = "none";
  if (r.foreign && r.foreign.length > 0) holder = "foreign";
  else if (own && r.peer_holds) holder = "both";
  else if (own) holder = "self";
  else if (r.peer_holds) holder = "peer";
  return {
    upstream: r.upstream || "?",
    dr: r.dr,
    self: { id: s.node || "?", role: s.role, attached: r.attached, cost: r.own_cost },
    peer: { id: s.peer.node || (s.node === "a" ? "b" : "a"), role: s.peer.role, attached: s.peer.attached, routed: r.peer_routed, cost: r.peer_cost },
    holder,
    addresses: r.floating?.length ? r.floating : (r.local ?? []),
    foreign: r.foreign ?? [],
    known: r.known,
  };
}

/** holderTone colours the arrows: one holder is right, none or two is not. */
export function holderTone(h: Holder, maintenance: boolean): Tone {
  if (h === "self" || h === "peer") return "ok";
  if (h === "none") return maintenance ? "warn" : "err";
  return "err";
}

/* ------------------------------------------------------------ alerts */

/** ALERT_HELP explains each controller alert: what it means and what to do. */
export const ALERT_HELP: Record<string, string> = {
  "peer-silent-routed":
    "Neither heartbeat path hears the peer, yet the routers still reach it: a split. No node promotes over a routed peer; check the pair link (ha0, WireGuard over the transit network) and the management network.",
  "foreign-holder":
    "A router outside the pair announces one of the service addresses. Neither node promotes while it does; find that router (its ID is listed) and remove the route.",
  "dr-not-upstream":
    "On the transit network the OSPF DR is not the upstream router set for the pair. The pair reads the routers' view through the upstream router; give it the highest priority there.",
  "waiting-routers": "This node is not attached to the upstream router: it waits for OSPF. Check the transit interface, OSPF on the router and the upstream router ID.",
  isolated:
    "The active node lost the upstream router while the standby still has it. Its API refuses writes; it stops its services after the isolation timer so the standby can take over.",
  "pair-degraded": "No standby could take over for a while: the pair has no failover right now. The reason is in the text.",
  "maintenance-long": "Maintenance mode has been on for long. Automatic failover is off while it is: turn it off when the work is done.",
  "term-high": "The term (one up per promotion) nears the floor of the floating cost. Dissolve and make the pair again before it reaches 59999.",
  clock: "chrony reports the clock is not synchronised. The heartbeats are refused more than two minutes off; fix NTP.",
  identity:
    "The two nodes do not agree on the pair's settings (service addresses, upstream router or router IDs): neither takes over from the other. Set the same upstream router on both and redeploy the same plan.",
  "bad-peer": "Heartbeats arrive but are refused (authentication, protocol or identity). The pair keys or versions differ; the text says which.",
  "own-cost": "The active node's router-LSA does not carry every service address at its floating cost. The reconcile corrects it; it is critical when it lasts.",
  watchdog: "The controller is not feeding the watchdogs: the host reboots when the softdog margin runs out. The text names what stalls.",
  "reboot-loop": "Three unclean boots within 30 minutes: the softdog is left disarmed so the host stops rebooting. Find the cause in the journal.",
  "archive-failed": "The standby could not archive its data before a re-seed; the re-seed waits. Free space under /var/lib/easyims/ha/archive.",
  "data-behind": "This node took over before its data caught up (the data grace ran out): the last changes on the old active node may be missing.",
  "floating-outside-active": "A service address is on this node's interfaces while it is not active. The controller removes it.",
  "implausible-cost": "A floating cost outside the pair's range was read. The controller ignores it; check the routers' configuration.",
  "override-routing": "A forced promotion overrode the routing check. Make sure the other node really is down.",
  "peer-cost": "The peer announces the service addresses at a cost that does not match its term.",
  "reseed-archived": "The standby archived its data before a re-seed; the archive is listed on Actions.",
  sysrq: "The controller rebooted the host (sysrq) because a role change did not finish in time.",
  "heartbeat-path":
    "One heartbeat path is down while the other still works: the pair still fails over correctly, but a second fault would leave it blind. Check the path named (the pair link over the transit network, or the management network).",
  replication:
    "Replication from the active node is broken on the standby (MariaDB): its data falls behind and it cannot take over. Re-seed the standby from Actions if it does not recover.",
};

/** alertHelp is the explanation of an alert key ("" when unknown). */
export function alertHelp(key: string): string {
  return ALERT_HELP[key] ?? "";
}

/* ------------------------------------------------------------ pairing */

/** formatCode groups a join code by four for reading aloud. */
export function formatCode(code: string): string {
  const c = code.replace(/[^0-9A-Za-z]/g, "").toUpperCase();
  return c.replace(/(.{4})(?=.)/g, "$1-");
}

/** normCode reads a typed code: Crockford base32, dashes and spaces ignored, I/L as 1, O as 0 ("" when not a code). */
export function normCode(code: string): string {
  const c = code
    .toUpperCase()
    .replace(/[\s-]/g, "")
    .replace(/[IL]/g, "1")
    .replace(/O/g, "0");
  return /^[0-9A-HJKMNP-TV-Z]{20}$/.test(c) ? c : "";
}

/** normFingerprint reads a SHA-256 fingerprint in any case, with or without colons ("" when not one). */
export function normFingerprint(fp: string): string {
  const h = fp.replace(/[\s:]/g, "").toUpperCase();
  if (!/^[0-9A-F]{64}$/.test(h)) return "";
  return h.match(/.{2}/g)!.join(":");
}

/** fingerprintsMatch compares two fingerprints as typed. */
export function fingerprintsMatch(a: string, b: string): boolean {
  const x = normFingerprint(a);
  return x !== "" && x === normFingerprint(b);
}

/** countdown is the time left on a join code: "14:05", or "expired". */
export function countdown(expires: string, nowMs: number): string {
  const left = Math.floor((Date.parse(expires) - nowMs) / 1000);
  if (!(left > 0)) return "expired";
  return `${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}`;
}

const IPV4 = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/;

/** isIPv4 accepts a dotted quad. */
export function isIPv4(v: string): boolean {
  return IPV4.test(v.trim());
}

export interface AddrSet {
  management: string;
  transit: string;
  loopback: string;
  link: string;
}

export interface PairForm {
  peer_address: string;
  fingerprint: string;
  code: string;
  upstream_rid: string;
  own: AddrSet;
  peer: AddrSet;
}

export const ADDR_KEYS: (keyof AddrSet)[] = ["management", "transit", "loopback", "link"];

/**
 * peerAddressError mirrors the node's refusals for the joining node's
 * address (the certificate probe and the pairing session): an IPv4 address
 * without a port (the node uses this product's web UI port), not loopback,
 * link-local, multicast, unspecified or broadcast. The node also refuses its
 * own addresses and the IMS's service addresses.
 */
export function peerAddressError(v: string): string | undefined {
  const a = v.trim();
  if (!a) return "The joining node's management address is required.";
  if (/^\d+(\.\d+){3}:\d+$/.test(a)) return "The address only: the port is this product's web UI port.";
  if (!isIPv4(a)) return "The joining node's management IPv4 address (not a name or a URL).";
  const [o1, o2] = a.split(".").map(Number);
  if (a === "0.0.0.0") return "The unspecified address is not a node.";
  if (o1 === 127) return "A loopback address is this node.";
  if (o1 === 169 && o2 === 254) return "A link-local address is refused.";
  if (o1 >= 224 && o1 <= 239) return "A multicast address is refused.";
  if (a === "255.255.255.255") return "The broadcast address is refused.";
  return undefined;
}

/**
 * pairFormErrors checks the Make a pair form before anything is sent; the
 * node checks everything again. Keys are the form's field paths. In replace
 * mode the addresses are the pair's and are not asked.
 */
export function pairFormErrors(f: PairForm, mode: "pair" | "replace"): Record<string, string> {
  const e: Record<string, string> = {};
  const pa = peerAddressError(f.peer_address);
  if (pa) e.peer_address = pa;
  if (!normFingerprint(f.fingerprint)) e.fingerprint = "Paste the 64-hex-digit SHA-256 fingerprint the joining node's page shows.";
  if (!normCode(f.code)) e.code = "The join code has 20 letters and digits (dashes optional).";
  if (mode === "replace") return e;
  if (!isIPv4(f.upstream_rid)) e.upstream_rid = "The upstream router's OSPF router ID (IPv4).";
  const seen = new Map<string, string>();
  for (const side of ["own", "peer"] as const) {
    for (const k of ADDR_KEYS) {
      const path = `${side}.${k}`;
      const v = f[side][k].trim();
      if (!isIPv4(v)) {
        e[path] = "An IPv4 address.";
        continue;
      }
      if (seen.has(v)) e[path] = `Also used for ${seen.get(v)}.`;
      else seen.set(v, path);
    }
  }
  if (isIPv4(f.upstream_rid) && seen.has(f.upstream_rid.trim())) e.upstream_rid = "The upstream router is not one of the pair's addresses.";
  return e;
}

export interface CheckLike {
  name: string;
  ok: boolean;
  warning?: boolean;
  detail?: string;
}

/** blockingCheck is the first failed check that stops the pairing (warnings do not). */
export function blockingCheck(checks: CheckLike[] | undefined): CheckLike | null {
  return (checks ?? []).find((c) => !c.ok && !c.warning) ?? null;
}

export interface StepLike {
  name: string;
  state: string;
  disrupts?: string;
  notes?: string[];
}
export interface ProgressLike {
  kind: string;
  state: string;
  dry_run?: boolean;
  steps: StepLike[];
  error?: string;
}

/**
 * settingsReview is the Settings review dialog's state, from the changes it
 * was opened with: a snapshot, because once a change is applied the
 * refreshed settings have nothing left to change, and the dialog must still
 * show what was applied and not offer Apply again.
 */
export function settingsReview(
  reviewed: { key: string }[],
  plans: Record<string, ProgressLike | Error>,
  results: Record<string, ProgressLike | Error>,
  busy: boolean,
): { planFailed: boolean; applied: boolean; canApply: boolean } {
  const bad = (p: ProgressLike | Error | undefined) => p instanceof Error || p?.state === "failed";
  const planFailed = reviewed.some((c) => bad(plans[c.key]));
  const applied = reviewed.length > 0 && reviewed.every((c) => !bad(results[c.key]) && (results[c.key] as ProgressLike | undefined)?.state === "done");
  const planned = reviewed.length > 0 && reviewed.every((c) => plans[c.key] !== undefined);
  const canApply = planned && !busy && !planFailed && Object.keys(results).length === 0;
  return { planFailed, applied, canApply };
}

/** progressView sums a step list up: done / total, the step running or failed. */
export function progressView(p: ProgressLike | undefined | null): { done: number; total: number; pct: number; current?: StepLike; failed?: StepLike } {
  const steps = p?.steps ?? [];
  const done = steps.filter((s) => s.state === "done").length;
  const total = steps.length;
  return {
    done,
    total,
    pct: total ? Math.round((done / total) * 100) : 0,
    current: steps.find((s) => s.state === "running"),
    failed: steps.find((s) => s.state === "failed"),
  };
}

/** stepTone colours a step's state. */
export function stepTone(state: string): Tone {
  switch (state) {
    case "done":
      return "ok";
    case "running":
      return "info";
    case "failed":
      return "err";
    default:
      return "neutral";
  }
}

/** STAGE_TEXT words a pairing session's stage. */
export const STAGE_TEXT: Record<string, string> = {
  adopt: "making this node the pair's active node (adopt)",
  replace: "pointing the pair link at the replacement (replace)",
  bundle: "making the bundle",
  send: "sending the bundle",
  join: "the joining node joins as the standby",
};

/** offerStateText words a join code's state on the joining node. */
export function offerStateText(state: string): { text: string; tone: Tone } {
  switch (state) {
    case "waiting":
      return { text: "Waiting for the other node", tone: "info" };
    case "contacted":
      return { text: "The other node proved the code", tone: "info" };
    case "accepted":
      return { text: "Bundle received: joining", tone: "ok" };
    case "expired":
      return { text: "Expired: make a new code", tone: "warn" };
    case "burnt":
      return { text: "Burnt after five wrong attempts: make a new code", tone: "err" };
    default:
      return { text: state, tone: "neutral" };
  }
}

/* ------------------------------------------------------------ confirmations */

/** forceReleasePhrase is what the operator types to force a release. */
export function forceReleasePhrase(node: string): string {
  return `release node ${node}`;
}

export const DISSOLVE_PHRASE = "dissolve the pair";

/** typedOK compares a typed confirmation, case and outer spaces ignored. */
export function typedOK(typed: string, phrase: string): boolean {
  return typed.trim().toLowerCase() === phrase.toLowerCase();
}

/* ------------------------------------------------------------ history */

export interface EventLike {
  at: string;
  kind: string;
  level: string;
  title: string;
  detail?: string;
  key?: string;
  actor?: string;
  result?: string;
}

export type EventFilter = "all" | "role" | "alert" | "action";

/** filterEvents keeps the events of a kind whose words contain the text. */
export function filterEvents<T extends EventLike>(events: T[], kind: EventFilter, text: string): T[] {
  const q = text.trim().toLowerCase();
  return events.filter((e) => {
    if (kind === "alert" && e.kind !== "alert" && e.kind !== "alert_cleared") return false;
    if (kind !== "all" && kind !== "alert" && e.kind !== kind) return false;
    if (!q) return true;
    return [e.title, e.detail, e.key, e.actor].some((s) => s && s.toLowerCase().includes(q));
  });
}

/** eventTone colours an event. */
export function eventTone(e: EventLike): Tone {
  if (e.kind === "alert_cleared") return "ok";
  if (e.level === "critical") return "err";
  if (e.level === "warning") return "warn";
  return e.kind === "role" ? "info" : "neutral";
}

/** ACTION_TEXT words the audit log's HA actions. */
export const ACTION_TEXT: Record<string, string> = {
  "ha.switchover": "Switchover",
  "ha.cluster_switchover": "Make active (any pair of the cluster, from a diagram)",
  "ha.maintenance": "Maintenance mode",
  "ha.reseed": "Re-seed of the standby",
  "ha.force_release": "Forced release",
  "ha.dissolve": "Dissolve the pair",
  "ha.dissolve.finished": "Dissolve ended (its outcome)",
  "ha.leave": "Left the pair",
  "ha.leave.auth_failed": "Leave the pair: sign-in refused",
  "ha.settings.upstream": "Upstream router set",
  "ha.settings.transit_bfd": "Transit BFD set",
  "ha.pairing.offer": "Join code made",
  "ha.pairing.offer_cancel": "Join code cancelled",
  "ha.pairing.check": "Pairing checked",
  "ha.pairing.start": "Pairing started",
  "ha.pairing.retry": "Pairing resumed",
  "ha.pairing.cancel": "Pairing session removed",
  "ha.pairing.peer_hello": "The other node proved the join code",
  "ha.pairing.peer_bundle": "Pair bundle received",
  "ha.pairing.peer_retry": "The other node asked to retry the join",
};

/** maintenanceReason is the reason of the newest maintenance-on entry ("" when none). */
export function maintenanceReason(events: (EventLike & { data?: unknown })[]): string {
  for (const e of events) {
    if (e.kind !== "action" || e.title !== "ha.maintenance") continue;
    const d = (e.data ?? {}) as { on?: boolean; reason?: string };
    return d.on ? (d.reason ?? "") : "";
  }
  return "";
}

/* ------------------------------------------------------------ field help */

/**
 * HA_FIELD_HELP explains every field the page shows or asks for. The keys are
 * the API's field paths (settings body, pairing form, status rows); the
 * coverage test checks each one has an explanation.
 */
export const HA_FIELD_HELP: Record<string, string> = {
  // Identity (node.yaml), both nodes.
  "identity.id": "Node a or b. Node a is the node the pair was made from; the names stay when the roles change.",
  "identity.hostname": "The host's name, as recorded when the pair was made.",
  "identity.management": "The address the web UI and SSH use; the second heartbeat path runs between the two management addresses.",
  "identity.transit": "The node's address on the transit network to the upstream router; OSPF runs here and WireGuard carries the pair link over it.",
  "identity.loopback": "The node's own /32 on lo, its OSPF router ID; it never moves.",
  "identity.link": "The node's address inside the pair link (ha0): heartbeats, replication and file sync.",
  "identity.wireguard_public_key": "The node's WireGuard public key for the pair link. The private key stays on the node, root only.",
  // Pair-wide settings.
  upstream_rid:
    "The OSPF router ID of the router both nodes attach to. The controller reads the routers' view through it: a node promotes only when the walk from this router reaches it and no other node announces the service addresses. Both nodes must carry the same value.",
  transit_bfd:
    "This node's switch for OSPF BFD on the transit interface. BFD drops a dead neighbour in under a second; turn it on only after measuring that the hosts never stall longer than BFD's detection time, or a stall moves the IMS.",
  "routing_bfd.enabled": "The routing settings' BFD for OSPF on the transit interface (Network > Routing). BFD runs only when this and transit BFD are both on.",
  "routing_bfd.rx_ms": "BFD's receive interval in milliseconds (Network > Routing > BFD).",
  "routing_bfd.tx_ms": "BFD's transmit interval in milliseconds.",
  "routing_bfd.multiplier": "Missed BFD packets before the neighbour counts as down: detection time = multiplier × the slower interval.",
  "routing_bfd.effective": "Whether BFD runs on this node now: the routing setting and transit BFD both on.",
  "peer_reported.upstream_rid": "The peer's upstream router, from its heartbeats; it must equal this node's.",
  "peer_reported.transit_bfd": "The peer's transit BFD switch, from its heartbeats.",
  // Heartbeats and the pair link.
  "heartbeat.link": "Heartbeat path 1: inside the encrypted pair link (UDP port shown), over the transit network.",
  "heartbeat.management": "Heartbeat path 2: between the management addresses, so a transit fault alone never looks like a dead peer.",
  "heartbeat.port": "The UDP port of the heartbeats on both paths; authenticated with the pair key (HMAC), replay-protected.",
  "pair_link.port": "WireGuard's UDP port on the transit network, between the two transit addresses.",
  "pair_link.carries": "What runs inside the pair link.",
  alert_delivery:
    "Where the controller's alerts go. This product has no notification channels yet: read them here, on the standby page, in the controller's journal or with the CLI.",
  timers: "The controller's timers are fixed in the build: together they make the safety argument of the failover (no two active nodes). They are shown, not set.",
  files: "The files the pairing and the controller write. Hand edits to live files win, except where a file is the controller's: it puts its lines back.",
  // Pairing form.
  peer_address: "The joining node's management address, as its page shows it (host or host:port; the port of this page is assumed).",
  fingerprint:
    "The SHA-256 fingerprint of the joining node's HTTPS certificate, from its Pairing tab. This node connects only to a server with this certificate: compare it character by character.",
  code: "The one-time join code from the joining node's Pairing tab: 15 minutes, used once, burnt after five wrong attempts. It never crosses the network: it keys the proof and the sealed bundle.",
  "own.management": "This node's management address (the address this page was opened at, normally).",
  "own.transit": "This node's address on the transit network; it must be on one of this host's interfaces.",
  "own.loopback": "This node's OSPF router ID /32 on lo (its loopback, as in the routing settings).",
  "own.link": "This node's address inside the pair link: any unused /32, outside every network the IMS routes.",
  "peer.management": "The joining node's management address.",
  "peer.transit": "The joining node's address on the same transit network; the joining node must have the transit interface of the same name.",
  "peer.loopback": "The joining node's OSPF router ID /32.",
  "peer.link": "The joining node's address inside the pair link.",
  // Status rows.
  "status.role": "The node's role: active serves the IMS; standby keeps a copy and its services stopped; promoting and demoting are the steps between; fault means it cannot serve until the cause is fixed.",
  "status.term": "The pair's promotion counter: each promotion takes a higher term. The active node announces the service addresses at floating cost 60000 − term, so the newest active wins at the routers.",
  "status.data_term": "The term of the data this node holds; behind its term, the data has not caught up with the latest promotion.",
  "status.health": "The node's critical checks: its units and a database write probe.",
  "status.failing": "The checks failing now.",
  "status.watchdog": "Whether the controller feeds systemd's watchdog and the softdog; a starved softdog reboots the host.",
  "status.maintenance": "Maintenance mode: no automatic failover and no promotion while the pair is worked on. A planned switchover still works.",
  "status.action": "The role change in progress, with its reason and deadline, or what the controller is doing.",
  // Pair link keys (Settings tab).
  "rekey.scope":
    "Whose WireGuard key is replaced. Both nodes is the default and what to pick after a key was exposed (a log, a backup, a shared screen). This node only or the other node only changes one key; the public key of the new one is still sent to the other side.",
  "rekey.downtime":
    "The pair link ha0 is deleted and made again with the new keys on both nodes within about a second of each other: it is down for about 2 to 5 seconds. The management heartbeat keeps running, and the controller counts the peer lost only when neither path hears it for 3 seconds, so there is no failover. Database replication reconnects by itself.",
  "rekey.rollback":
    "Each node keeps its old keys (root only) until the other has confirmed the new link, then shreds them. If the link does not come up, this node puts its old keys back and tells the other to do the same; a node that cannot be reached puts them back by itself after 90 seconds.",
  "rekey.proof":
    "The new public keys travel over the management network between the two web UIs. Each message carries a proof made with the pair key (the one that signs the heartbeats), so a stranger cannot put a key of its own on the pair link. Nothing secret is sent.",
  "rekey.not_covered":
    "Only the pair link's WireGuard keys change. The pair key (heartbeats), the replication passwords and the certificates stay as they are.",
  "status.cost": "The OSPF cost a node announces the service addresses at: 60000 minus its term on the active node. The routers send traffic to the lowest cost; a standby announces nothing.",
  "status.max_stall": "The longest gap between two ticks of the controller's decision loop since it started. A paused VM or a stalled host shows here; a few tenths of a second is normal.",
  "status.routing.attached": "The walk from the upstream router reaches this node (OSPF adjacency and its router-LSA).",
  "status.routing.dr": "The OSPF designated router on the transit network: it should be the upstream router.",
  "status.routing.holders": "Who announces the service /32s and at what cost, as this node reads the routers' database.",
  "status.routing.exclusive": "No router but this node announces the service addresses: the condition for a promotion.",
  "status.heartbeats": "How long ago a valid heartbeat came on each path. Fine within 3 s, late within 10 s; the peer counts as lost after 10 s on both.",
  "status.replication": "MariaDB's binary-log position on each node, and how far apart they are.",
  "status.takeover": "Whether the standby could take over now, and every reason it could not.",
  "status.alerts": "The controller's active alerts, each with what it means.",
  "core.link": "The packet core this IMS is linked to (Packet core, Core link): its API address, and its nodes when the core is itself a high-availability pair.",
  "core.node": "One node of the core: its role in the core's last manifest, whether it answered the link's last call (only the core's active node serves the link API) and the BGP loopback this IMS peers with.",
  "core.session": "One IMS node's own BGP session with one core node, as that IMS node's FRR reports it: each IMS node peers with every core node, so a core switchover finds the sessions already up. The core's active node announces the UE pools; the standby's session stays up and announces nothing.",
  "core.pair": "The core is itself an active/standby pair: its pair link, management heartbeat and replication, and the service /32s it announces, as the core reported them in its last manifest. Each IMS node peers with both core nodes, so either can take over with the UE pools already learned.",
  "core.prefixes": "Prefixes this IMS node announces to the core node (sent) and learns from it (received). The UE pools arrive from the core's active node; without them the IMS cannot route to the phones.",
  "files.sync": "The standby copies the files the database replication does not carry (SMS and MMS stores, Asterisk databases, voicemail and MMS content) from the active node every 30 s. A pass that would delete a large part of a tree is refused and raises an alert.",
};

/** The scopes of a pair link key rotation, as the API's node field takes them. */
export type RekeyScope = "both" | "this" | "peer";

/** rekeyScopeLabel names a scope for the node ids of this pair. */
export function rekeyScopeLabel(scope: RekeyScope, self: string, peer: string): string {
  const a = (self || "?").toUpperCase();
  const b = (peer || "?").toUpperCase();
  if (scope === "this") return `Node ${a} only`;
  if (scope === "peer") return `Node ${b} only`;
  return `Both nodes (${a} and ${b})`;
}

/** REKEY_WARNING is what the confirmation says happens. */
export const REKEY_WARNING =
  "ha0 drops for a few seconds; the management heartbeat keeps the pair up. The network functions keep serving and nothing fails over. The old keys are put back if the other node does not confirm the new link.";

/** rekeyRunning: the operation record is a rotation that is still going. */
export function rekeyRunning(op: { kind?: string; state?: string } | null | undefined): boolean {
  return !!op && op.kind === "rekey" && op.state === "running";
}

/** fieldHelp is the explanation of a field key ("" when unknown). */
export function fieldHelp(key: string): string {
  return HA_FIELD_HELP[key] ?? "";
}

/**
 * settingsFieldKeys flattens a settings body to the field keys the Settings
 * tab shows (identity fields once for both nodes): the coverage test checks
 * every one has an explanation.
 */
export function settingsFieldKeys(body: Record<string, unknown>): string[] {
  const keys = new Set<string>();
  const node = (body.node ?? {}) as { self?: Record<string, unknown> };
  for (const k of Object.keys(node.self ?? {})) keys.add(`identity.${k}`);
  for (const k of ["upstream_rid", "transit_bfd"]) keys.add(k);
  for (const k of Object.keys((body.routing_bfd ?? {}) as object)) if (k !== "interface" && k !== "ospf") keys.add(`routing_bfd.${k}`);
  for (const k of Object.keys((body.peer_reported ?? {}) as object)) if (k !== "known") keys.add(`peer_reported.${k}`);
  for (const p of (body.heartbeat_paths ?? []) as { id: string }[]) keys.add(`heartbeat.${p.id}`);
  keys.add("heartbeat.port");
  for (const k of Object.keys((body.pair_link ?? {}) as object)) if (k === "port" || k === "carries") keys.add(`pair_link.${k}`);
  keys.add("alert_delivery");
  keys.add("timers");
  keys.add("files");
  return [...keys];
}

/** LEAVE_PHRASE is the typed confirmation of a forced leave (the API's LeaveForcePhrase). */
export const LEAVE_PHRASE = "leave the pair";

/** The standby's answer to POST /api/v1/ha/leave. */
export interface LeaveResult {
  progress: ProgressLike;
  needs_force: boolean;
}

/**
 * leaveOutcome is what the standby's Leave the pair dialog shows after a
 * check (dry run) or a leave: done (the node left; its web UI restarts as a
 * single node), ready (the check passed), force (only a forced leave may
 * run: the peer is silent or reports this node lost) or refused.
 */
export function leaveOutcome(r: LeaveResult): { kind: "done" | "ready" | "force" | "refused"; text: string } {
  const p = r.progress;
  const err = (p.error ?? "").replace(/^step \d+ \([^)]*\): /, "");
  if (p.state === "done") {
    return p.dry_run
      ? { kind: "ready", text: "The check passed: this node may leave the pair." }
      : { kind: "done", text: "This node left the pair. Its web UI restarts as a single node; this page moves to the sign-in by itself." };
  }
  if (r.needs_force) return { kind: "force", text: err.replace(/^leaving needs --force: /, "") };
  return { kind: "refused", text: err || "The leave did not finish." };
}

/**
 * unfinishedTakeOut is the kind of a dissolve or a leave that stopped
 * half-way ("" otherwise), from the archives: its directory still holds
 * the marker (the agent's own record, whatever the last run's progress
 * says). The node then reads as a single node, and the operation must be
 * run again to finish (it goes on from the marker).
 */
export function unfinishedTakeOut(archives?: { kind: string; unfinished?: boolean }[] | null): "" | "dissolve" | "leave" {
  const a = (archives ?? []).find((x) => x.unfinished && (x.kind === "dissolve" || x.kind === "leave"));
  return a ? (a.kind as "dissolve" | "leave") : "";
}

/**
 * liveJoin is the state of a join this (unpaired) node should still show:
 * "running" or "failed" (resumed from the other node). A finished join is
 * a past pairing that a leave or a dissolve ended: it neither shows nor
 * keeps the node from making a new join code.
 */
export function liveJoin(join?: { state: string } | null): "" | "running" | "failed" {
  return join?.state === "running" || join?.state === "failed" ? join.state : "";
}

/* ------------------------------------------------------------ diagram model */

type HAPositionLike = HAStatusLike["position"];

export interface DiagramNode {
  id: string;
  self: boolean;
  role: string;
  attached: boolean;
  term: number;
  dataTerm: number;
  cost?: number;
  healthWords: string;
  management?: string;
  mariadb: string;
  mongo: string;
  /** This node announces the service addresses. */
  holds: boolean;
  /** Announcing is right (one holder) as opposed to a double announcement. */
  holdsOk: boolean;
  /** The other node announces them (so this one showing none is right). */
  otherHolds: boolean;
  addresses: string[];
  known: boolean;
  /** The node's own addresses (from the node identity); empty strings when unknown. */
  loopback: string;
  link: string;
  /** Not eligible to take over (standby or fault), with the reason when known. */
  notEligible?: string;
}

/** The addresses of one node (node.yaml): its /32, the ha0 pair-link address and management. */
export interface DiagramIdentity {
  id: string;
  loopback?: string;
  link?: string;
  management?: string;
}

export interface DiagramNotice {
  tone: Tone;
  text: string;
}

export interface PairDiagramModel {
  upstream: string;
  dr?: string;
  /** Node a first, node b second, whichever is this node. */
  nodes: [DiagramNode, DiagramNode];
  holder: Holder;
  holderTone: Tone;
  holderWords: string;
  /** Pair-wide conditions worth a banner: failover, lost peer, maintenance, not eligible. */
  notices: DiagramNotice[];
}

/** pairNotices lists the conditions the drawing calls out, worst first. */
export function pairNotices(s: HAStatusLike): DiagramNotice[] {
  const out: DiagramNotice[] = [];
  if (s.action && s.action.kind) out.push({ tone: "warn", text: `Failover in Progress: ${capFirst(s.action.kind)}${s.action.reason ? ` (${s.action.reason})` : ""}` });
  if (s.peer?.lost) out.push({ tone: "err", text: `Peer Lost: ${nodeName(s.peer.node || (s.node === "a" ? "b" : "a"))} Is Silent on Both Heartbeat Paths` });
  if (s.maintenance) out.push({ tone: "warn", text: "Maintenance Mode: No Automatic Failover" });
  if (s.role === "standby" && s.eligible === false) out.push({ tone: "warn", text: `Standby Cannot Take Over${s.not_eligible ? `: ${capFirst(s.not_eligible)}` : ""}` });
  else if (s.peer?.role === "standby" && s.peer.eligible === false && !s.peer.lost) out.push({ tone: "warn", text: "Standby Cannot Take Over Right Now" });
  if (s.isolated) out.push({ tone: "err", text: "Isolated: This Node Lost the Upstream Router" });
  return out;
}

const mongoTime = (ts: string): string => {
  const t = new Date(ts);
  return isNaN(t.getTime()) || t.getFullYear() < 1971 ? "—" : t.toISOString().slice(11, 19) + "Z";
};

/**
 * pairDiagramModel turns the live status into what the Overview drawing
 * shows: node a on the left, node b on the right (whichever is this node),
 * each with its figures, the node(s) announcing the service addresses, and
 * the one-line verdict. Pure, so it is tested without a browser.
 */
export function pairDiagramModel(s: HAStatusLike, ids: DiagramIdentity[] = []): PairDiagramModel {
  const p = pairPicture(s);
  const selfIsB = s.node === "b";
  const idOf = (id: string) => ids.find((i) => i.id === id);
  const holdsSelf = p.holder === "self" || p.holder === "both";
  const holdsPeer = p.holder === "peer" || p.holder === "both";
  const single = p.holder === "self" || p.holder === "peer";
  const self: DiagramNode = {
    id: p.self.id,
    self: true,
    role: s.role,
    attached: p.self.attached,
    term: s.term,
    dataTerm: s.data_term,
    cost: p.self.cost,
    healthWords: healthText(s.health),
    mariadb: s.position.mariadb,
    mongo: mongoTime(s.position.mongo),
    holds: holdsSelf,
    holdsOk: single,
    otherHolds: holdsPeer,
    addresses: holdsSelf ? p.addresses : [],
    known: p.known,
    loopback: idOf(p.self.id)?.loopback ?? "",
    link: idOf(p.self.id)?.link ?? "",
    notEligible: s.role === "standby" || s.role === "fault" ? (s.eligible === false ? s.not_eligible || "not eligible" : undefined) : undefined,
  };
  if (!self.management) self.management = idOf(p.self.id)?.management || undefined;
  const peer: DiagramNode = {
    id: p.peer.id,
    self: false,
    role: s.peer.role,
    attached: p.peer.attached,
    term: s.peer.term,
    dataTerm: s.peer.data_term,
    cost: p.peer.cost,
    healthWords: healthText(s.peer.health),
    management: s.peer.management || undefined,
    mariadb: s.peer.position.mariadb,
    mongo: mongoTime(s.peer.position.mongo),
    holds: holdsPeer,
    holdsOk: single,
    otherHolds: holdsSelf,
    addresses: holdsPeer ? p.addresses : [],
    known: p.known,
    loopback: idOf(p.peer.id)?.loopback ?? "",
    link: idOf(p.peer.id)?.link ?? "",
    notEligible: s.peer.role === "standby" || s.peer.role === "fault" ? (s.peer.eligible === false ? "not eligible" : undefined) : undefined,
  };
  if (!peer.management) peer.management = idOf(p.peer.id)?.management || undefined;
  let holderWords: string;
  switch (p.holder) {
    case "none":
      holderWords = p.known ? "Advertised by No Node" : "Unknown (No Fresh OSPF Reading)";
      break;
    case "both":
      holderWords = "Advertised by Both Nodes (Lower Cost Wins)";
      break;
    case "foreign":
      holderWords = `Also Advertised Outside the Pair: ${p.foreign.join(", ")}`;
      break;
    default:
      holderWords = `Advertised by ${nodeName(holdsSelf ? self.id : peer.id)}`;
  }
  return {
    upstream: p.upstream,
    dr: p.dr,
    nodes: selfIsB ? [peer, self] : [self, peer],
    holder: p.holder,
    holderTone: p.known ? holderTone(p.holder, s.maintenance) : "neutral",
    holderWords,
    notices: pairNotices(s),
  };
}

/** replicationParts words the two databases' replication for the drawing: "MariaDB: In Step", "MongoDB: 3 s Apart". */
export function replicationParts(self: HAPositionLike, peer: HAPositionLike): string[] {
  const out: string[] = [];
  if (self.mariadb && peer.mariadb) out.push(self.mariadb === peer.mariadb ? "MariaDB: In Step" : "MariaDB: Positions Differ");
  const a = Date.parse(self.mongo);
  const b = Date.parse(peer.mongo);
  if (!isNaN(a) && !isNaN(b) && new Date(a).getFullYear() > 1970 && new Date(b).getFullYear() > 1970) {
    const lag = Math.abs(Math.round((a - b) / 1000));
    out.push(lag === 0 ? "MongoDB: In Step" : `MongoDB: ${lag} s Apart`);
  }
  return out.length ? out : ["Position: None Yet"];
}

/**
 * replicationView words the replication wire. With the peer lost, or neither
 * heartbeat heard within 10 s, the peer's positions are old: the state is
 * unknown and the text says what was last known and how old it is.
 */
export function replicationView(s: HAStatusLike, now: number): { stale: boolean; lines: string[] } {
  const parts = replicationParts(s.position, s.peer.position);
  const lastHeard = [s.peer.seen_link, s.peer.seen_mgmt].reduce<string | undefined>((best, t) => {
    const a = ageSeconds(t, now);
    if (a === null) return best;
    return best === undefined || a < (ageSeconds(best, now) as number) ? t : best;
  }, undefined);
  const silent = heartbeatTone(s.peer.seen_link, now) === "err" && heartbeatTone(s.peer.seen_mgmt, now) === "err";
  if (!s.peer.lost && !silent) return { stale: false, lines: parts.slice(0, 3) };
  return {
    stale: true,
    lines: ["State: Unknown (Peer Not Heard)", ...parts.map((t, i) => (i === 0 ? `Last Known: ${t}` : t)), lastHeard ? `Last Heard: ${ageText(lastHeard, now)}` : "Last Heard: Never"],
  };
}

/* ------------------------------------------------------------ drawing words */

/** capFirst capitalises the first letter: "healthy" to "Healthy". */
export const capFirst = (t: string): string => (t ? t.charAt(0).toUpperCase() + t.slice(1) : t);

/** nodeName names a node with its capital letter: "a" to "Node A". */
export const nodeName = (id: string): string => `Node ${(id || "?").toUpperCase()}`;

/** areaText shows an OSPF area: dotted quads below 0.1.0.0 as a number ("0.0.0.0" to "0"), others as entered. */
export function areaText(area: string): string {
  const m = /^(\d+)\.(\d+)\.(\d+)\.(\d+)$/.exec(area.trim());
  if (!m) return area.trim();
  const [a, b, c, d] = m.slice(1).map(Number);
  return a === 0 && b === 0 ? String(c * 256 + d) : area.trim();
}

export interface RoutingStatusLike {
  ospf?: {
    neighbors?: { router_id: string; interface: string }[] | null;
    interfaces?: { name: string; area: string; address?: string; passive?: boolean; neighbors?: number }[] | null;
  } | null;
}

/** subnetOf is the network of an IPv4 interface address: "192.0.2.22/24" to "192.0.2.0/24"; "" when it is not one. */
export function subnetOf(cidr?: string): string {
  const m = /^(\d+)\.(\d+)\.(\d+)\.(\d+)\/(\d+)$/.exec((cidr ?? "").trim());
  if (!m) return "";
  const len = Number(m[5]);
  const oct = m.slice(1, 5).map(Number);
  if (len > 32 || oct.some((o) => o > 255)) return "";
  const ip = ((oct[0] << 24) | (oct[1] << 16) | (oct[2] << 8) | oct[3]) >>> 0;
  const mask = len === 0 ? 0 : (0xffffffff << (32 - len)) >>> 0;
  const n = (ip & mask) >>> 0;
  return `${n >>> 24}.${(n >>> 16) & 255}.${(n >>> 8) & 255}.${n & 255}/${len}`;
}

/**
 * transitInfo is the transit network as this node's OSPF sees it: the area
 * and subnet of the interface the upstream router is a neighbor on, else of
 * the only interface with neighbors. Empty strings when not known.
 */
export function transitInfo(r: RoutingStatusLike | null | undefined, upstream: string): { area: string; subnet: string } {
  const ifs = r?.ospf?.interfaces ?? [];
  const n = (r?.ospf?.neighbors ?? []).find((x) => x.router_id === upstream);
  let own = n ? ifs.find((i) => i.name === n.interface) : undefined;
  if (!own) {
    const live = ifs.filter((i) => !i.passive && (i.neighbors ?? 0) > 0);
    if (live.length === 1) own = live[0];
  }
  return own ? { area: own.area ? areaText(own.area) : "", subnet: subnetOf(own.address) } : { area: "", subnet: "" };
}

/* ------------------------------------------------------------ linked packet core */

/** NodeIfaces are a node's interface names by role, as the node reported them (none are known here: the chips stay off). */
export interface NodeIfaces {
  transit?: string;
  management?: string;
  link?: string;
  bgp?: string;
}

export interface CoreNeighborLike {
  address: string;
  remote_as: number;
  state: string;
  up_seconds: number;
  sent: number;
  received: number;
  reset_cause?: string;
  /** The core node that owns the neighbor address (a or b), when known. */
  core_node?: string;
}
export interface FileSyncLike {
  known: boolean;
  at?: string | null;
  last_ok?: string | null;
  ok: boolean;
  error?: string;
  checked: number;
  written: number;
  trashed: number;
  refused: string[];
}
export interface CoreIMSNodeLike {
  node: string;
  local?: boolean;
  reported: boolean;
  detail?: string;
  at?: string | null;
  sessions: CoreNeighborLike[];
  files?: FileSyncLike;
}
export interface CoreNodeLike {
  node: string;
  hostname?: string;
  base_url: string;
  role?: string;
  answered_last: boolean;
  serving: boolean;
  bgp_address?: string;
}
/** One node of the core's own pair, as the core reported it. */
export interface CorePairNodeLike {
  id: string;
  hostname?: string;
  role?: string;
  management?: string;
  bgp_address?: string;
  version?: string;
  /** The node announces the core's service /32s now; absent when the core cannot tell. */
  holds?: boolean | null;
}
export interface CorePairHealthLike {
  link_up?: boolean | null;
  heartbeat_up?: boolean | null;
  replication_ok?: boolean | null;
  replication_lag_seconds?: number | null;
  replication_from?: string;
}
/** CorePairLike is the core's own pair, as its last manifest reported it. */
export interface CorePairLike {
  node?: string;
  nodes: CorePairNodeLike[];
  health?: CorePairHealthLike | null;
  /** The core pair's service /32s (its floating addresses). */
  service?: string[] | null;
}
export interface CoreBodyLike {
  paired: boolean;
  linked: boolean;
  core_url?: string;
  core_ui_url?: string;
  core_pair: boolean;
  core_asn?: number;
  last_error?: string;
  core: CoreNodeLike[];
  nodes: CoreIMSNodeLike[];
  core_pair_report?: CorePairLike | null;
  core_pair_report_at?: string | null;
}

/** durationText words a number of seconds: 45 s, 7 min, 2 h 4 min, 3 d 2 h. */
export function durationText(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min`;
  if (s < 86400) {
    const m = Math.floor((s % 3600) / 60);
    return `${Math.floor(s / 3600)} h${m ? ` ${m} min` : ""}`;
  }
  const h = Math.floor((s % 86400) / 3600);
  return `${Math.floor(s / 86400)} d${h ? ` ${h} h` : ""}`;
}

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

/** One BGP session of an IMS node with a core node, as the diagram draws it. */
export interface CoreWire {
  /** The IMS node and the core node it peers with ("" for a single core). */
  ims: string;
  core: string;
  tone: Tone;
  /** Dashed: the session is down, unknown or absent. */
  dashed: boolean;
  /** State and uptime: "BGP Up: 2 h 4 min", "BGP Down (Active)". */
  line1: string;
  /** What the IMS node announces and learns. */
  line2: string;
  /** The session is Established. */
  up: boolean;
  /** The neighbor address (the core node's loopback), "" when there is no session. */
  address: string;
  /** Prefix counts and the reset cause, for the hover text. */
  hover: string;
  /** For the drawing: UP, DOWN, UNKNOWN or NO NEIGHBOR. */
  state: string;
  /** UE pools (prefixes) the IMS node learns from the core node. */
  received: number;
  /** For the drawing: the detail lines, "Uptime: 2 h 4 min", "Learning: 3 UE Pools". */
  lines: string[];
}

export interface CoreNodeView {
  node: string;
  hostname: string;
  base: string;
  role: string;
  serving: boolean;
  answeredLast: boolean;
  bgp: string;
}

/** CoreCardModel is the single core's card in the drawing, built like a node card. */
export interface CoreCardModel {
  status: { word: string; tone: Tone };
  rows: { k: string; v: string; mono?: boolean; tone?: Tone }[];
}

/** CorePairCard is one core node's card in the drawing. */
export interface CorePairCard {
  id: string;
  /** "EasyOpen5GS A" */
  title: string;
  hostname: string;
  role: string;
  /** The node whose API answers the link (it serves the link). */
  serving: boolean;
  rows: { k: string; v: string; mono?: boolean; tone?: Tone }[];
  /** The service /32s this node announces (empty when it announces none or it is not known). */
  service: string[];
  /** When it announces none: "None: Peer Advertises Them", "None Advertised", "Unknown" or "Not Reported". */
  serviceNote: string;
  serviceTone: Tone;
}

/** CorePairWire is one IMS node's BGP session with one core node. */
export interface CorePairWire extends CoreWire {
  /** "BGP: Node A To Core B (UP)" */
  title: string;
}

/** PairLine is one of the three lines between the two nodes of a pair, as that pair reports it. */
export interface PairLine {
  key: "link" | "heartbeat" | "replication";
  /** "Pair Link: WireGuard", "Management Heartbeat", "Replication: A -> B" */
  title: string;
  tone: Tone;
  /** Dashed: down or not reported. */
  dashed: boolean;
  /** "In Step", "3 s Apart", "Not Following", "Down", "Not Reported"; "" when up. */
  detail: string;
  /** Replication: the node the data is copied from ("" when unknown or another line). */
  from: string;
}

export interface CorePairModel {
  cards: CorePairCard[];
  /** One wire per IMS node and core node. */
  wires: CorePairWire[];
  /** When EasyIMS read the core's report (its last manifest read): the lines glow once per report. */
  at: string;
  /** The pair link, the management heartbeat and the replication, in that order. */
  lines: PairLine[];
}

export interface CoreModel {
  linked: boolean;
  /** The core is a pair of two nodes. */
  pair: boolean;
  /** The core's name: its node's hostname, else the host of its API. */
  name: string;
  url: string;
  uiUrl: string;
  asn: number;
  lastError: string;
  nodes: CoreNodeView[];
  /** One wire per IMS node and core node. */
  wires: CoreWire[];
  /** The single core's card for the drawing. */
  card: CoreCardModel;
  /** The core as a pair: a card per core node, the wires and the pair's three lines; null for a single core. */
  pairView: CorePairModel | null;
  /** Every session of every IMS node (the table under the diagram). */
  rows: { ims: string; reported: boolean; detail: string; s: CoreNeighborLike; wire: CoreWire }[];
  /** Conditions worth a banner: no session to the serving core node from the active IMS node. */
  warnings: { tone: Tone; text: string }[];
}

/** coreName is a core node's short name: "Core A" ("Core" for a single core). */
export const coreName = (id: string): string => (id ? `Core ${id.toUpperCase()}` : "Core");

/** hostOf is the host of a URL ("https://192.0.2.5:8443/" to "192.0.2.5"), "" when it is not one. */
export function hostOf(u?: string): string {
  if (!u) return "";
  try {
    return new URL(u).hostname.replace(/^\[|\]$/g, "");
  } catch {
    return "";
  }
}

/** wrapWords breaks text into lines of at most n characters (a longer word stays whole). */
export function wrapWords(t: string, n: number): string[] {
  const out: string[] = [];
  let cur = "";
  for (const w of t.split(/\s+/).filter(Boolean)) {
    if (cur && cur.length + 1 + w.length > n) {
      out.push(cur);
      cur = w;
    } else cur = cur ? `${cur} ${w}` : w;
  }
  if (cur) out.push(cur);
  return out;
}

/** coreWire words one session (or the lack of one). */
export function coreWire(ims: string, core: string, s: CoreNeighborLike | undefined, n: { reported: boolean; detail?: string }): CoreWire {
  const to = `IMS ${nodeName(ims)} to Core ${nodeName(core || "-")}`;
  if (!n.reported) {
    const detail = n.detail || "this node did not report";
    return { ims, core, tone: "neutral", dashed: true, line1: "Not Known", line2: capFirst(detail), up: false, address: "", hover: `${to}: not known (${detail})`, state: "UNKNOWN", received: 0, lines: wrapWords(capFirst(detail), 34).slice(0, 3) };
  }
  if (!s) {
    const detail = "This node has no session with that core node";
    return { ims, core, tone: "neutral", dashed: true, line1: "No BGP Neighbor", line2: detail, up: false, address: "", hover: `${to}: no BGP neighbor`, state: "NO NEIGHBOR", received: 0, lines: wrapWords(detail, 34).slice(0, 3) };
  }
  const up = s.state === "Established";
  const hover = `${to} (${s.address}, AS ${s.remote_as}): ${s.state}${up ? ` for ${durationText(s.up_seconds)}` : ""}; sent ${s.sent}, received ${s.received} prefixes${s.reset_cause ? `; last reset: ${s.reset_cause}` : ""}`;
  if (!up) {
    return {
      ims,
      core,
      tone: "err",
      dashed: true,
      line1: `BGP Down (${s.state || "Unknown"})`,
      line2: s.reset_cause ? `Last Reset: ${capFirst(s.reset_cause)}` : "Learning Nothing",
      up: false,
      address: s.address,
      hover,
      state: "DOWN",
      received: 0,
      lines: [`State: ${s.state || "Unknown"}`, ...(s.reset_cause ? [`Last Reset: ${capFirst(s.reset_cause)}`] : [])],
    };
  }
  const learning = s.received > 0 ? plural(s.received, "UE Pool", "UE Pools") : "Nothing";
  const sent = s.sent > 0 ? plural(s.sent, "Prefix", "Prefixes") : "Nothing";
  return {
    ims,
    core,
    tone: "ok",
    dashed: false,
    line1: `BGP Up: ${durationText(s.up_seconds)}`,
    line2: `Announcing: ${sent}, Learning: ${learning}`,
    up: true,
    address: s.address,
    hover,
    state: "UP",
    received: s.received,
    lines: [`Uptime: ${durationText(s.up_seconds)}`, `Learning: ${learning}`],
  };
}

/** sessionFor picks the session of an IMS node that belongs to a core node. */
function sessionFor(n: CoreIMSNodeLike, c: CoreNodeLike, single: boolean): CoreNeighborLike | undefined {
  const mine = n.sessions.filter((s) => (c.bgp_address && s.address === c.bgp_address) || (!!c.node && s.core_node === c.node));
  const pool = mine.length > 0 ? mine : single ? n.sessions : [];
  return pool.find((s) => s.state === "Established") ?? pool[0];
}

/** upPoolsText words what a core node sends the IMS nodes: "3 To Node A, 3 To Node B", "None Sent". */
function upPoolsText(wires: CoreWire[]): string {
  const from = wires.filter((w) => w.up && w.received > 0);
  return from.length === 0 ? "None Sent" : from.map((w) => `${w.received} To ${nodeName(w.ims)}`).join(", ");
}

/**
 * pairLines words a pair's three lines as that pair reports them: the pair
 * link and the management heartbeat (up, down or not reported) and the
 * replication with its direction. Drawn A above B, the arrow reads top to
 * bottom: "A -> B" when A is the source.
 */
export function pairLines(h: CorePairHealthLike | null | undefined): PairLine[] {
  const path = (key: "link" | "heartbeat", title: string, up: boolean | null | undefined): PairLine =>
    up == null ? { key, title, tone: "neutral", dashed: true, detail: "Not Reported", from: "" } : up ? { key, title, tone: "ok", dashed: false, detail: "", from: "" } : { key, title, tone: "err", dashed: true, detail: "Down", from: "" };
  const from = h?.replication_from === "a" || h?.replication_from === "b" ? h.replication_from : "";
  const lag = h?.replication_lag_seconds;
  let repl: PairLine;
  if (!h || (h.replication_ok == null && lag == null && !from)) repl = { key: "replication", title: "Replication", tone: "neutral", dashed: true, detail: "Not Reported", from: "" };
  else {
    const title = from === "a" ? "Replication: A -> B" : from === "b" ? "Replication: A <- B" : "Replication: No Active Node";
    const detail = h.replication_ok === false ? (lag != null && lag > 0 ? `${durationText(lag)} Behind` : "Not Following") : h.replication_ok == null ? "State Not Reported" : lag != null && lag >= 1 ? `${durationText(lag)} Apart` : "In Step";
    const tone: Tone = h.replication_ok === false || !from ? "err" : h.replication_ok ? "ok" : "neutral";
    repl = { key: "replication", title, tone, dashed: tone !== "ok", detail, from };
  }
  return [path("link", "Pair Link: WireGuard", h?.link_up), path("heartbeat", "Management Heartbeat", h?.heartbeat_up), repl];
}

/** pairLinesText is the three lines in one phrase: "Pair Link: WireGuard (Down), Replication: A -> B (In Step)". */
export function pairLinesText(lines: PairLine[]): string {
  return lines.map((l) => (l.detail ? `${l.title} (${l.detail})` : l.title)).join(", ");
}

/**
 * corePairModel draws the core as the pair its last manifest reported: a
 * card per core node (role, BGP /32, management address, version, whether
 * its API serves the link, the UE pools it sends, its service /32s), a wire
 * per IMS node and core node, and the pair's three lines. Roles come from
 * the report, else from the core nodes. null for a single core.
 */
export function corePairModel(b: CoreBodyLike, nodes: CoreNodeView[], wires: CoreWire[]): CorePairModel | null {
  const rep = b.core_pair_report ?? null;
  const ids = [...new Set([...nodes.map((n) => n.node), ...(rep?.nodes ?? []).map((n) => n.id)])].filter(Boolean).sort();
  if (!b.linked || ids.length < 2) return null;
  const svc = rep?.service ?? [];
  const cards = ids.map((id): CorePairCard => {
    const rn = rep?.nodes.find((n) => n.id === id);
    const cn = nodes.find((n) => n.node === id);
    const role = rn?.role || cn?.role || "";
    const serving = !!cn && (cn.serving || cn.answeredLast);
    const mine = wires.filter((w) => w.core === id);
    const bgp = rn?.bgp_address || cn?.bgp || "";
    const mgmt = rn?.management || hostOf(cn?.base) || "";
    const version = rn?.version || "";
    const rows: CorePairCard["rows"] = [
      { k: "BGP /32", v: bgp || "—", mono: !!bgp },
      { k: "MGMT", v: mgmt || "—", mono: !!mgmt },
      { k: "Version", v: version || "—", mono: !!version },
      serving ? { k: "IMS Link", v: "Serving" } : { k: "IMS Link", v: "Not Serving", tone: role === "active" ? ("warn" as Tone) : undefined },
      { k: "UE Pools", v: upPoolsText(mine), tone: role === "active" && !mine.some((w) => w.up && w.received > 0) ? ("warn" as Tone) : undefined },
    ];
    const holds = rn?.holds;
    const peerHolds = (rep?.nodes ?? []).some((o) => o.id !== id && o.holds === true);
    const service = holds === true ? svc : [];
    const serviceNote = !rep || svc.length === 0 ? "Not Reported" : holds == null ? "Unknown" : peerHolds ? "None: Peer Advertises Them" : "None Advertised";
    const serviceTone: Tone = holds === false && !peerHolds && role === "active" ? "warn" : "neutral";
    return { id, title: `EasyOpen5GS ${id.toUpperCase()}`, hostname: rn?.hostname || cn?.hostname || "", role, serving, rows, service, serviceNote, serviceTone };
  });
  const pw: CorePairWire[] = wires
    .filter((w) => ids.includes(w.core))
    .map((w) => ({ ...w, title: `BGP: ${nodeName(w.ims)} To ${coreName(w.core)} (${w.state})`, lines: w.state === "UP" ? w.lines.filter((x) => x.startsWith("Learning")) : w.lines.slice(0, 2) }));
  return { cards, wires: pw, at: b.core_pair_report_at ?? "", lines: pairLines(rep?.health) };
}

/**
 * coreModel turns GET /ha/core and the IMS nodes' roles into what the page
 * shows: the core's node boxes, one wire per IMS node and core node, the
 * table rows, and the warnings (the active IMS node has no established
 * session to the core node that serves). null while the answer is not
 * known; linked false gives the empty placeholder.
 */
export function coreModel(b: CoreBodyLike | null | undefined, roles: Record<string, string>): CoreModel | null {
  if (!b) return null;
  const empty: CoreModel = { linked: false, pair: false, name: "", url: "", uiUrl: "", asn: 0, lastError: "", nodes: [], wires: [], card: { status: { word: "Not Linked", tone: "neutral" }, rows: [] }, pairView: null, rows: [], warnings: [] };
  if (!b.linked) return { ...empty, rows: rowsOf(b, []) };
  const single = b.core.length <= 1;
  const nodes: CoreNodeView[] = b.core.map((c) => ({ node: c.node, hostname: c.hostname ?? "", base: c.base_url, role: c.role ?? "", serving: c.serving, answeredLast: c.answered_last, bgp: c.bgp_address ?? "" }));
  const wires: CoreWire[] = [];
  for (const n of b.nodes) for (const c of b.core) wires.push(coreWire(n.node, c.node, sessionFor(n, c, single), n));
  const pairView = corePairModel(b, nodes, wires);
  const warnings: { tone: Tone; text: string }[] = [];
  const active = Object.keys(roles).find((k) => roles[k] === "active");
  for (const w of wires) {
    if (b.core.length > 0 && w.core !== (b.core.find((c) => c.serving)?.node ?? b.core[0].node)) continue;
    if (b.paired && w.ims !== active) continue;
    if (w.tone === "err") warnings.push({ tone: "err", text: `${nodeName(w.ims)}'s BGP session to the serving ${coreName(w.core)} is down: the IMS cannot reach the UE pools` });
    else if (w.tone === "neutral") warnings.push({ tone: "warn", text: `${nodeName(w.ims)}'s session with the serving ${coreName(w.core)} cannot be read: ${w.line2}` });
  }
  if (pairView) {
    const servingId = b.core.find((c) => c.serving)?.node ?? b.core[0]?.node;
    for (const w of pairView.wires) {
      if (w.core === servingId || (b.paired && w.ims !== active) || w.tone !== "err") continue;
      const card = pairView.cards.find((c) => c.id === w.core);
      if (card?.role === "standby") warnings.push({ tone: "warn", text: `${nodeName(w.ims)}'s BGP session to the standby ${coreName(w.core)} is down: after a core takeover it would have no route to the UE pools` });
    }
    const bad = pairView.lines.filter((l) => l.tone === "err");
    if (bad.length > 0) warnings.push({ tone: "err", text: `The core pair reports a problem: ${pairLinesText(bad)}` });
  }
  if (b.last_error) warnings.push({ tone: "warn", text: `The last call to the core failed: ${b.last_error}` });
  const name = nodes[0]?.hostname || hostOf(b.core_url) || "";
  const pools = upPoolsText(wires);
  const mgmt = hostOf(b.core_url) || hostOf(nodes[0]?.base);
  const rows: CoreCardModel["rows"] = [
    { k: "BGP /32", v: nodes[0]?.bgp || "—", mono: !!nodes[0]?.bgp },
    { k: "BGP AS", v: b.core_asn ? String(b.core_asn) : "—", mono: !!b.core_asn },
    { k: "MGMT", v: mgmt || "—", mono: !!mgmt },
    { k: "IMS Link", v: nodes[0] && (nodes[0].serving || nodes[0].answeredLast) ? "Serving" : "Not Serving", tone: nodes[0] && (nodes[0].serving || nodes[0].answeredLast) ? undefined : ("warn" as Tone) },
    { k: "UE Pools", v: pools, tone: pools === "None Sent" ? ("warn" as Tone) : undefined },
  ];
  const status = warnings.some((w) => w.tone === "err") ? { word: "Attention", tone: "err" as Tone } : warnings.length ? { word: "Attention", tone: "warn" as Tone } : { word: "Linked", tone: "ok" as Tone };
  return { linked: true, pair: b.core_pair, name, url: b.core_url ?? "", uiUrl: b.core_ui_url ?? "", asn: b.core_asn ?? 0, lastError: b.last_error ?? "", nodes, wires, card: { status, rows }, pairView, rows: rowsOf(b, wires), warnings };
}

function rowsOf(b: CoreBodyLike, wires: CoreWire[]): CoreModel["rows"] {
  const out: CoreModel["rows"] = [];
  for (const n of b.nodes)
    for (const s of n.sessions) {
      const w = wires.find((x) => x.ims === n.node && x.address === s.address) ?? coreWire(n.node, s.core_node ?? "", s, n);
      out.push({ ims: n.node, reported: n.reported, detail: n.detail ?? "", s, wire: w });
    }
  return out;
}

/** fileSyncView words a standby's file sync state for its card. */
export function fileSyncView(f: FileSyncLike | undefined | null, nowMs: number): { tone: Tone; text: string; rows: [string, string][] } | null {
  if (!f || !f.known) return null;
  const rows: [string, string][] = [
    ["Last Pass", f.at ? ageTitle(f.at, nowMs) : "Never"],
    ["Last Success", f.last_ok ? ageTitle(f.last_ok, nowMs) : "Never"],
    ["Work Done", `${f.checked} Checked, ${f.written} Copied, ${f.trashed} Moved to the Trash`],
  ];
  if (f.error) rows.push(["Error", f.error]);
  if (f.refused.length > 0) rows.push(["Refused Trees", f.refused.join(", ")]);
  const tone: Tone = !f.ok ? "err" : f.refused.length > 0 ? "warn" : "ok";
  const text = !f.ok ? "File Sync: Failing" : f.refused.length > 0 ? "File Sync: Deletions Refused" : "File Sync: OK";
  return { tone, text, rows };
}

/** nodeRoles maps the node ids to their roles from the status (this node and its peer). */
export function nodeRoles(s: HAStatusLike): Record<string, string> {
  const peer = s.peer?.node || (s.node === "a" ? "b" : "a");
  return { [s.node || "a"]: s.role, [peer]: s.peer?.role ?? "" };
}

/**
 * alignRows gives two side-by-side panels the same rows in the same order,
 * so they line up row by row: a row only one side has shows missing on the
 * other (the heartbeat carries less of the peer than a node knows of
 * itself). Rows are [label, value, help key?].
 */
export function alignRows<V>(a: [string, V, string?][], b: [string, V, string?][], missing: V): [[string, V, string?][], [string, V, string?][]] {
  const labels: string[] = [];
  for (const rs of [a, b]) {
    rs.forEach((row, i) => {
      if (labels.includes(row[0])) return;
      const after = i > 0 ? labels.indexOf(rs[i - 1][0]) : -1;
      labels.splice(after + 1, 0, row[0]);
    });
  }
  const find = (rs: [string, V, string?][], k: string) => rs.find((row) => row[0] === k);
  const fill = (rs: [string, V, string?][]): [string, V, string?][] => labels.map((k) => find(rs, k) ?? [k, missing, (find(a, k) ?? find(b, k))?.[2]]);
  return [fill(a), fill(b)];
}
