/*
 * The EasyCore cluster diagram's model: the cluster view (schema
 * easycore.cluster/v1, as the packet core publishes it in GET /ha/cluster
 * and in its link manifests) turned into what the diagram draws, for every
 * product's HA page alike.
 *
 * SHARED FILE: byte-identical in EasyOpen5GS, EasyIMS and EasyDNS
 * (web/src/lib/cluster.ts), with clusterlayout.ts, ClusterDiagram.tsx and the
 * tests listed in cluster.shared.json. Change it in the core first, copy it to the other two
 * and update the hashes there (clustershared.test.ts fails on any drift).
 * Nothing here may depend on one product: the only per-product input is
 * which node the page is served from (ClusterHere).
 */

export type ClusterKind = "core" | "ims" | "epdg" | "dns";
export type ClusterTone = "ok" | "warn" | "err" | "info" | "neutral";

/** The model's version. */
export const CLUSTER_SCHEMA = "easycore.cluster/v1";

/** Every pair kind, in the model's order (the diagram's columns, left to right, are clusterlayout.ts's DRAW_ORDER). */
export const CLUSTER_KINDS: ClusterKind[] = ["core", "ims", "epdg", "dns"];

export interface ClusterAddress {
  address: string;
  purpose: string;
  holder?: string;
}

export interface ClusterHealth {
  link_up?: boolean | null;
  heartbeat_up?: boolean | null;
  replication_ok?: boolean | null;
  replication_lag_seconds?: number | null;
  last_pulse?: string | null;
}

export interface ClusterNode {
  id: string;
  hostname?: string;
  management?: string;
  transit?: string;
  loopback?: string;
  link?: string;
  ns_name?: string;
  role: string;
  answering?: boolean | null;
  version?: string;
  last_heard?: string | null;
  detail?: string;
}

export interface ClusterPair {
  kind: string;
  product: string;
  name?: string;
  state: string;
  paired: boolean;
  active?: string;
  degraded: boolean;
  reason?: string;
  floating?: ClusterAddress[] | null;
  nodes?: ClusterNode[] | null;
  health?: ClusterHealth | null;
  source: string;
  at?: string | null;
}

/** One end of a BGP session: the pair's kind and its node. */
export interface ClusterBGPEnd {
  pair: string;
  node: string;
}

/** One BGP session from a core node to a node of another pair, as that core node's FRR reads it. */
export interface ClusterBGPSession {
  from: ClusterBGPEnd;
  to: ClusterBGPEnd;
  /** The neighbor address the core node peers with. */
  address?: string;
  /** FRR's word: Established, Active, Connect, OpenSent, OpenConfirm, Idle. */
  state: string;
  up_since?: string | null;
  prefixes_sent?: number | null;
  prefixes_received?: number | null;
}

export interface ClusterModel {
  schema: string;
  at: string;
  reporter: string;
  pairs?: ClusterPair[] | null;
  /** Every BGP session of the core nodes with the other pairs' nodes; absent from an older core (not reported). */
  bgp?: ClusterBGPSession[] | null;
}

/** ClusterHere is the node this page is served from: its pair's kind and the node (a or b). */
export interface ClusterHere {
  kind: ClusterKind;
  node: string;
}

/** The pair titles, as the diagram heads each column. */
export const CLUSTER_TITLES: Record<ClusterKind, string> = { core: "Packet Core", ims: "EasyIMS", epdg: "ePDG", dns: "EasyDNS" };

/** The pairs that take the UE pools from the core over eBGP: a line per session, each core node with each of their nodes, "Not Configured" until sessions exist. */
export const BGP_KINDS: ClusterKind[] = ["ims", "dns"];

/** Why a pair has no BGP, on its header (shown while it has no sessions). */
export const BGP_NONE_NOTE: Partial<Record<ClusterKind, string>> = { epdg: "BGP: None Needed, User Plane in GTP to the UPF" };

/** The pairs' short names on a BGP session's label ("Core A → IMS B"). */
export const CHIP_NAMES: Record<ClusterKind, string> = { core: "Core", ims: "IMS", epdg: "ePDG", dns: "DNS" };

/** The products' names when the model gives none. */
export const CLUSTER_PRODUCTS: Record<ClusterKind, string> = { core: "EasyOpen5GS", ims: "EasyIMS", epdg: "EasyCore-ePDG", dns: "EasyDNS" };

/** The node's own /32 row label: the core and EasyIMS peer over BGP from it; EasyDNS serves its name server on it. */
const LOOPBACK_LABEL: Record<ClusterKind, string> = { core: "BGP /32", ims: "BGP /32", epdg: "Loopback", dns: "NS /32" };

/** Purpose words of the floating addresses. */
export const PURPOSE_WORDS: Record<string, string> = {
  "core-nf": "Core NF",
  ims: "IMS",
  epdg: "SWu",
  aaa: "AAA",
  "epdg-service": "ePDG",
  "dns-auth": "Authoritative",
  "dns-recursive": "Recursive",
};

/** Where an entry was read from, in words. */
export const SOURCE_WORDS: Record<string, string> = {
  local: "Its Own HA Controller",
  link: "The Link Heartbeat",
  owner: "The EasyDNS API",
  poll: "Each Node's Role",
  none: "Nothing to Read",
};

/** The pair states in words and tones. */
export const STATE_VIEW: Record<string, { word: string; tone: ClusterTone }> = {
  ok: { word: "OK", tone: "ok" },
  degraded: { word: "Degraded", tone: "warn" },
  down: { word: "Down", tone: "err" },
  unknown: { word: "Unknown", tone: "neutral" },
  absent: { word: "Not Set Up", tone: "neutral" },
};

/** Two-column pills show at most this many floating addresses; single-column ones three. */
export const PILLS_TWO_COL = 6;
export const PILLS_ONE_COL = 3;

export const capFirst = (s: string) => (s ? s[0].toUpperCase() + s.slice(1) : s);
export const nodeTitle = (id: string) => `Node ${id.toUpperCase()}`;

/** ageWords is how long ago an instant was: "Now", "4 s Ago", "3 Min Ago", "2 h Ago"; "" when unknown. */
export function ageWords(iso: string | null | undefined, nowMs: number): string {
  if (!iso) return "";
  const t = Date.parse(iso);
  if (Number.isNaN(t) || t <= 0) return "";
  const s = Math.max(0, Math.round((nowMs - t) / 1000));
  if (s < 2) return "Now";
  if (s < 120) return `${s} s Ago`;
  if (s < 7200) return `${Math.round(s / 60)} Min Ago`;
  if (s < 172800) return `${Math.round(s / 3600)} h Ago`;
  return `${Math.round(s / 86400)} Days Ago`;
}

/** durationWords: "0.4 s", "12 s", "3 Min". */
export function durationWords(sec: number): string {
  if (sec < 10) return `${Math.round(sec * 10) / 10} s`;
  if (sec < 120) return `${Math.round(sec)} s`;
  return `${Math.round(sec / 60)} Min`;
}

/** upWords is a session's uptime: "40 s", "12 Min", "5 h 3 Min", "2 d 21 h". */
export function upWords(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} Min`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ${Math.floor((s % 3600) / 60)} Min`;
  return `${Math.floor(s / 86400)} d ${Math.floor((s % 86400) / 3600)} h`;
}

/** roleView: a node's role as the diagram writes and colours it. */
export function roleView(role: string, answering?: boolean | null): { word: string; tone: ClusterTone | "standby" } {
  if (answering === false) return { word: "Down", tone: "err" };
  switch (role) {
    case "active":
      return { word: "Active", tone: "ok" };
    case "standby":
      return { word: "Standby", tone: "standby" };
    case "single":
      return { word: "Single", tone: "ok" };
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

export interface ClusterRow {
  k: string;
  v: string;
  mono: boolean;
  tone?: ClusterTone;
}

export interface ClusterPill {
  address: string;
  purpose: string;
}

export interface ClusterNodeView {
  id: "a" | "b";
  title: string;
  /** The host name (mono), or what is known instead. */
  subtitle: string;
  subtitleMono: boolean;
  role: string;
  roleWord: string;
  roleTone: ClusterTone | "standby";
  /** The node is not known (the pair is unknown or not set up, or the node is missing): drawn grey. */
  greyed: boolean;
  /** There is no such node: a single node's empty B slot. */
  empty: boolean;
  rows: ClusterRow[];
  /** The node holds the pair's floating addresses (and announces them). */
  holds: boolean;
  pills: ClusterPill[];
  pillsMore: number;
  /** What the pill area says when the node holds none. */
  pillNote: string;
  pillTone: ClusterTone;
  floatCount: number;
  here: boolean;
  /** The node's path to the transit: up, down (it does not answer) or not known. */
  attach: "up" | "down" | "unknown";
  /** The node's own health, the chip beside its role in its card (word "" for an empty slot: no chip). */
  health: ClusterHealthView;
}

/** ClusterHealthView is one node's own health: OK (green), Failing (red: it does not answer, is in fault or reports a fault) or Not Known (grey); why says what it rests on. */
export interface ClusterHealthView {
  word: "" | "OK" | "Failing" | "Not Known";
  tone: ClusterTone;
  why: string;
}

export interface ClusterLineView {
  key: "link" | "heartbeat" | "replication";
  title: string;
  detail: string;
  tone: ClusterTone;
  dashed: boolean;
  /** The replication's arrow: down (A to B), up (B to A), none. */
  arrow: "down" | "up" | "";
  /** Changes on every new heartbeat: the line glows once per change. */
  pulseKey: string;
  /** What each end of the line says (Node A's end, then Node B's): the node's ha0 address, when the pair last heard it, whether it sends or receives the copy; "—" when not known. */
  ends: [string, string];
  /** The ends are addresses (drawn mono). */
  endsMono: boolean;
}

export interface ClusterPairView {
  kind: ClusterKind;
  title: string;
  product: string;
  name: string;
  state: string;
  stateWord: string;
  stateTone: ClusterTone;
  reason: string;
  /** "Read: The Link Heartbeat, 4 s Ago". */
  source: string;
  greyed: boolean;
  active: string;
  holder: string;
  paired: boolean;
  /** Floating pills: two per row (one purpose) or one per row with the purpose. */
  twoCol: boolean;
  /** The pair's state in its header when it is not simply OK ("State: Degraded", in its tone); null when the pair is OK with both nodes. */
  stateLine: ClusterNote | null;
  /** The lines under the pair's header: its BGP with the core, its other link to the core, or why it has no BGP. */
  notes: ClusterNote[];
  nodes: [ClusterNodeView, ClusterNodeView];
  lines: ClusterLineView[];
}

/** ClusterNote is one line under a pair's header, in its tone ("BGP: 4 of 4 Established", green). */
export interface ClusterNote {
  text: string;
  tone: ClusterTone;
}

/** ClusterSessionView is one BGP session, drawn as its own line from its core node to the other pair's node. */
export interface ClusterSessionView {
  /** The core node's id and the other node's: "ab" is Core A with the pair's Node B. */
  key: string;
  from: "a" | "b";
  to: "a" | "b";
  /** "Core A → IMS B". */
  title: string;
  /** The state: "Established: Up 2 d 21 h", "Down: Active", "Not Configured", "Not Known". */
  detail: string;
  /** The prefixes the core node sends and receives: "Sent: 3, Received: 1" ("" when not reported). */
  figures: string;
  tone: ClusterTone;
  dashed: boolean;
  /** Established. */
  up: boolean;
  /** The active core node's session with the pair's active node, Established: it carries the routes now (it flows). */
  live: boolean;
  /** The hover text: every figure of the session. */
  tip: string;
  /** The end labels: the core node's end, then the other pair's node's. */
  ends: [ClusterEnd, ClusterEnd];
}

/**
 * ClusterEnd is one end of a BGP session as its end label says it: the core
 * node's end names the session ("Core A → IMS B") and gives the state as that
 * node's FRR reads it; the other end names its node and the address the core
 * peers with ("IMS B: 192.0.2.10") and the state as it follows from that.
 * figure: the routes that end announces ("Announces: 3", "" when not
 * reported).
 */
export interface ClusterEnd {
  title: string;
  state: string;
  figure: string;
}

export interface ClusterLinkView {
  /** "bgp:ims", "bgp:dns" (a BGP bundle) or the pair's service link: "epdg", "dns". */
  key: string;
  bgp: boolean;
  from: ClusterKind;
  to: ClusterKind;
  title: string;
  lines: string[];
  tone: ClusterTone;
  dashed: boolean;
  /** Working: both ends serve (BGP: a session is Established). */
  up: boolean;
  /** BGP: the live session (the active core node's with the pair's active node) is Established. */
  live: boolean;
  /** BGP: every session, a line each, core node a first, then the pair's node a first (none when the pair is not set up). */
  sessions: ClusterSessionView[];
  /** The line under the other pair's header that says how this link is. */
  note: ClusterNote;
  pulseKey: string;
}

export interface ClusterView {
  pairs: ClusterPairView[];
  links: ClusterLinkView[];
  reporter: string;
  at: string;
  /** "Cluster View: From Core Node B, 3 s Ago". */
  footer: string;
  /** The transit's title: L3 when any node has a transit address. */
  transit: string;
  /** The whole picture in words, for screen readers. */
  summary: string;
  here: ClusterHere | null;
}

const isKind = (k: string): k is ClusterKind => (CLUSTER_KINDS as string[]).includes(k);
const serving = (p: ClusterPairView) => p.state === "ok" || p.state === "degraded";

/** unknownPair is the entry of a kind the model does not carry. */
function unknownPair(kind: ClusterKind, reason: string): ClusterPair {
  return { kind, product: CLUSTER_PRODUCTS[kind], state: "unknown", paired: false, degraded: false, reason, floating: [], nodes: [], source: "none" };
}

/** pairsOf is the model's four pairs, in order, one per kind: a kind it lacks is unknown. */
export function pairsOf(m: ClusterModel | null | undefined): ClusterPair[] {
  const got = new Map<string, ClusterPair>();
  for (const p of m?.pairs ?? []) if (p && isKind(p.kind) && !got.has(p.kind)) got.set(p.kind, p);
  const why = !m ? "the cluster view is not available" : m.schema && m.schema !== CLUSTER_SCHEMA ? `the cluster view is in an unknown schema (${m.schema})` : "the cluster view does not carry this pair";
  return CLUSTER_KINDS.map((k) => got.get(k) ?? unknownPair(k, why));
}

/** NO_END is what a line's end says when there is nothing known to say, as a card's empty row. */
const NO_END = "—";

function lineOf(key: "link" | "heartbeat", title: string, up: boolean | null | undefined, pulse: string, known: boolean, ends: [string, string]): ClusterLineView {
  const e = { ends, endsMono: key === "link" };
  if (!known) return { key, title, detail: "Not Known", tone: "neutral", dashed: true, arrow: "", pulseKey: "", ...e };
  if (up == null) return { key, title, detail: "Not Reported", tone: "neutral", dashed: true, arrow: "", pulseKey: "", ...e };
  return up ? { key, title, detail: "Up", tone: "ok", dashed: false, arrow: "", pulseKey: pulse, ...e } : { key, title, detail: key === "heartbeat" ? "Lost" : "Down", tone: "err", dashed: true, arrow: "", pulseKey: "", ...e };
}

/**
 * pairLines are the lines between a pair's two nodes: the pair link (ha0),
 * the heartbeat and, where the pair has databases to copy or reports it,
 * the replication from the active node. A single node has no pair link.
 * Each line's ends say what is at that end: the node's ha0 address, when
 * the pair last heard the node, whether it sends or receives the copy.
 */
export function pairLines(p: ClusterPair, kind: ClusterKind, known: boolean, nowMs = Date.now()): ClusterLineView[] {
  const nodeOf = (id: "a" | "b") => (p.nodes ?? []).find((x) => x.id === id);
  const both = (f: (n: ClusterNode | undefined) => string): [string, string] => (known ? [f(nodeOf("a")), f(nodeOf("b"))] : [NO_END, NO_END]);
  const addr = both((n) => n?.link || NO_END);
  if (known && !p.paired) return [{ key: "link", title: "ha0 Link", detail: "Single Node", tone: "neutral", dashed: true, arrow: "", pulseKey: "", ends: [addr[0], NO_END], endsMono: true }];
  const h = p.health ?? null;
  const pulse = h?.last_pulse ?? "";
  const heard = both((n) => `Heard: ${ageWords(n?.last_heard, nowMs) || NO_END}`);
  const out = [lineOf("link", "ha0 Link", h?.link_up, pulse, known, addr), lineOf("heartbeat", "Heartbeat", h?.heartbeat_up, pulse, known, heard)];
  const reported = h != null && (h.replication_ok != null || h.replication_lag_seconds != null);
  if (reported || kind === "core" || kind === "ims") {
    const from = p.active === "a" || p.active === "b" ? p.active : "";
    const roles: [string, string] = known && reported && from ? (from === "a" ? ["Sends", "Receives"] : ["Receives", "Sends"]) : [NO_END, NO_END];
    const e = { ends: roles, endsMono: false };
    let l: ClusterLineView;
    if (!known) l = { key: "replication", title: "Replication", detail: "Not Known", tone: "neutral", dashed: true, arrow: "", pulseKey: "", ...e };
    else if (!reported) l = { key: "replication", title: "Replication", detail: "Not Reported", tone: "neutral", dashed: true, arrow: "", pulseKey: "", ...e };
    else {
      const lag = h?.replication_lag_seconds;
      const dir = from === "a" ? "A -> B" : from === "b" ? "A <- B" : "No Active Node";
      const ok = h?.replication_ok;
      const state = ok === false ? (lag != null && lag > 0 ? `${durationWords(lag)} Behind` : "Not Following") : ok == null ? "Not Reported" : lag != null && lag >= 1 ? `${durationWords(lag)} Apart` : "In Step";
      const tone: ClusterTone = ok === false || !from ? "err" : ok ? "ok" : "neutral";
      l = { key: "replication", title: "Replication", detail: from ? `${dir}, ${state}` : dir, tone, dashed: tone !== "ok", arrow: tone === "ok" ? (from === "a" ? "down" : "up") : "", pulseKey: tone === "ok" ? pulse : "", ...e };
    }
    out.push(l);
  }
  return out;
}

/**
 * nodeHealth is a node's own health from what the model says of it: Failing
 * when it does not answer, is in fault or reports a fault (its detail); Not
 * Known when its pair or its role is not known; else OK (it answers, or its
 * pair reports its role).
 */
export function nodeHealth(n: ClusterNode | undefined, pairKnown: boolean): ClusterHealthView {
  const notKnown: ClusterHealthView = { word: "Not Known", tone: "neutral", why: "Not Known" };
  if (!n || !pairKnown) return notKnown;
  if (n.answering === false) return { word: "Failing", tone: "err", why: n.detail ? `Not Answering: ${capFirst(n.detail)}` : "Not Answering" };
  if (n.role === "fault") return { word: "Failing", tone: "err", why: n.detail ? `In Fault: ${capFirst(n.detail)}` : "In Fault" };
  if (n.detail) return { word: "Failing", tone: "err", why: capFirst(n.detail) };
  if (roleView(n.role || "unknown").tone === "neutral") return notKnown;
  return { word: "OK", tone: "ok", why: n.answering ? "Answering" : "Its Pair Reports Its Role" };
}

function nodeView(kind: ClusterKind, p: ClusterPair, id: "a" | "b", pairKnown: boolean, holder: string, twoCol: boolean, here: ClusterHere | null): ClusterNodeView {
  const n = (p.nodes ?? []).find((x) => x.id === id);
  const floats = (p.floating ?? []).filter((f) => (f.holder || holder) === id);
  const all = p.floating ?? [];
  const isHere = !!here && here.kind === kind && (here.node || "a") === id;
  const max = twoCol ? PILLS_TWO_COL : PILLS_ONE_COL;
  const base: ClusterNodeView = {
    id,
    title: nodeTitle(id),
    subtitle: "",
    subtitleMono: false,
    role: n?.role ?? "unknown",
    roleWord: "Unknown",
    roleTone: "neutral",
    greyed: true,
    empty: false,
    rows: [],
    holds: false,
    pills: [],
    pillsMore: 0,
    pillNote: "Unknown",
    pillTone: "neutral",
    floatCount: 0,
    here: isHere,
    attach: "unknown",
    health: nodeHealth(n, pairKnown),
  };
  const rowsFor = (x: ClusterNode | undefined): ClusterRow[] => {
    const r: ClusterRow[] = [
      { k: "MGMT", v: x?.management || "—", mono: !!x?.management },
      { k: "Transit", v: x?.transit || "—", mono: !!x?.transit },
      { k: LOOPBACK_LABEL[kind], v: x?.loopback || "—", mono: !!x?.loopback },
      { k: "ha0 Link", v: x?.link || "—", mono: !!x?.link },
    ];
    if (kind === "dns") r.push({ k: "NS Name", v: x?.ns_name || "—", mono: !!x?.ns_name });
    r.push({ k: "Version", v: x?.version || "—", mono: !!x?.version });
    if (x?.detail) r.push({ k: "Detail", v: capFirst(x.detail), mono: false, tone: "err" });
    return r;
  };
  if (!n) {
    // No such node: a single node's B slot, or a pair whose nodes are not known.
    const single = pairKnown && !p.paired && (p.nodes ?? []).length > 0;
    return {
      ...base,
      empty: single,
      subtitle: single ? "No Standby: Single Node" : p.state === "absent" ? "Not Part of This Stack" : "Not Known",
      rows: rowsFor(undefined),
      pillNote: single ? "None: No Pair" : "Unknown",
      health: single ? { word: "", tone: "neutral", why: "" } : base.health,
    };
  }
  const rv = roleView(n.role || "unknown", n.answering);
  const holds = pairKnown && holder === id && all.length > 0;
  return {
    ...base,
    subtitle: n.hostname || "Host Name Not Known",
    subtitleMono: !!n.hostname,
    role: n.role || "unknown",
    roleWord: rv.word,
    roleTone: rv.tone,
    greyed: !pairKnown || (rv.tone === "neutral" && !n.hostname && !n.management),
    rows: rowsFor(n),
    holds,
    pills: holds ? floats.slice(0, max).map((f) => ({ address: f.address, purpose: PURPOSE_WORDS[f.purpose] ?? capFirst(f.purpose) })) : [],
    pillsMore: holds ? Math.max(0, floats.length - max) : 0,
    floatCount: holds ? floats.length : 0,
    pillNote: !pairKnown ? "Unknown" : all.length === 0 ? "None" : holder && holder !== id ? `None: ${nodeTitle(holder)} Holds Them` : "None: No Node Holds Them",
    pillTone: !pairKnown || all.length === 0 || (holder && holder !== id) ? "neutral" : "warn",
    attach: n.answering === false ? "down" : pairKnown ? "up" : "unknown",
  };
}

/** pairView is one pair as the diagram draws it: always both nodes, A and B. */
export function pairView(p: ClusterPair, nowMs: number, here: ClusterHere | null): ClusterPairView {
  const kind = isKind(p.kind) ? p.kind : "core";
  const st = STATE_VIEW[p.state] ?? STATE_VIEW.unknown;
  const known = p.state !== "unknown" && p.state !== "absent";
  const active = p.active === "a" || p.active === "b" ? p.active : "";
  const holder = (p.floating ?? []).find((f) => f.holder === "a" || f.holder === "b")?.holder ?? active;
  const purposes = new Set((p.floating ?? []).map((f) => f.purpose));
  const twoCol = purposes.size <= 1 && (p.floating ?? []).length > 2;
  const age = ageWords(p.at, nowMs);
  const src = SOURCE_WORDS[p.source] ?? capFirst(p.source || "none");
  // The pair's state in its header: only when it says more than its nodes' chips (not OK, or one node only).
  const stateLine: ClusterNote | null = p.state !== "ok" ? { text: `State: ${st.word}`, tone: st.tone } : !p.paired && known ? { text: "State: Single Node", tone: "neutral" } : null;
  return {
    kind,
    title: CLUSTER_TITLES[kind],
    product: p.product || CLUSTER_PRODUCTS[kind],
    name: p.name ?? "",
    state: p.state,
    stateWord: st.word,
    stateTone: st.tone,
    reason: p.reason ? capFirst(p.reason) : "",
    source: `Read: ${src}${age && p.source !== "none" ? `, ${age}` : ""}`,
    greyed: !known,
    active,
    holder,
    paired: p.paired,
    twoCol,
    stateLine,
    notes: [],
    nodes: [nodeView(kind, p, "a", known, holder, twoCol, here), nodeView(kind, p, "b", known, holder, twoCol, here)],
    lines: pairLines(p, kind, known, nowMs),
  };
}

const isUp = (state: string) => state.toLowerCase() === "established";

/**
 * bgpLink is the core's BGP with one pair: a session per core node and node
 * of the pair (loopback to loopback), each drawn as its own line, green
 * Established, red down, grey when not configured or not known. sessions is
 * the model's bgp (undefined: an older core that leaves it out).
 */
function bgpLink(core: ClusterPairView, other: ClusterPairView, sessions: ClusterBGPSession[] | undefined, nowMs: number, atMs: number): ClusterLinkView {
  const kind = other.kind;
  const base = { key: `bgp:${kind}`, bgp: true, from: "core" as ClusterKind, to: kind, title: `BGP: Packet Core To ${other.title}`, pulseKey: "" };
  if (other.state === "absent") return { ...base, lines: [`Not Set Up: No ${other.title} Linked`], tone: "neutral", dashed: true, up: false, live: false, sessions: [], note: { text: "BGP: Not Set Up", tone: "neutral" } };
  const mine = (sessions ?? []).filter((x) => x.from.pair === "core" && x.to.pair === kind);
  // Not known: an older core that leaves the sessions out, or either pair not known (no sessions to show).
  const unknown = sessions === undefined || (mine.length === 0 && (core.greyed || other.greyed));
  const none = !unknown && mine.length === 0;
  // The core nodes whose sessions were read: a missing session of theirs is not configured, of another not known.
  const read = new Set((sessions ?? []).filter((x) => x.from.pair === "core").map((x) => x.from.node));
  const ids = (ns: ClusterNodeView[], extra: string[]) => [...new Set([...ns.filter((n) => !n.empty).map((n) => n.id), ...extra])].filter((id): id is "a" | "b" => id === "a" || id === "b").sort();
  const froms = ids(core.nodes, mine.map((x) => x.from.node));
  const tos = ids(other.nodes, mine.map((x) => x.to.node));
  const out: ClusterSessionView[] = [];
  let established = 0;
  let live = false;
  const activeOf = (p: ClusterPairView) => p.active || (p.nodes[0].role === "single" ? "a" : "");
  for (const f of froms)
    for (const t of tos) {
      const x = mine.find((m) => m.from.node === f && m.to.node === t);
      const title = `Core ${f.toUpperCase()} \u2192 ${CHIP_NAMES[kind]} ${t.toUpperCase()}`;
      const far = `${CHIP_NAMES[kind]} ${t.toUpperCase()}`;
      const s0 = { key: f + t, from: f, to: t, title, figures: "", up: false, live: false };
      if (!x) {
        const word = unknown ? "Not Known" : none || read.has(f) ? "Not Configured" : "Not Known";
        out.push({ ...s0, detail: word, tone: "neutral", dashed: true, tip: `${title}: ${word}`, ends: [{ title, state: word, figure: "" }, { title: far, state: word, figure: "" }] });
        continue;
      }
      const sent = x.prefixes_sent ?? null;
      const recv = x.prefixes_received ?? null;
      // Each end: what it announces (the core node's sent prefixes, the other node's received ones); the far end named with the address the core peers with.
      const ends = (state: string, farState: string): [ClusterEnd, ClusterEnd] => [
        { title, state, figure: sent !== null ? `Announces: ${sent}` : "" },
        { title: x.address ? `${far}: ${x.address}` : far, state: farState, figure: recv !== null ? `Announces: ${recv}` : "" },
      ];
      const figures = [sent !== null ? `Sent: ${sent}` : "", recv !== null ? `Received: ${recv}` : ""].filter(Boolean).join(", ");
      const tipFigures = `${sent !== null ? `, Prefixes Sent: ${sent}` : ""}${recv !== null ? `, Received: ${recv}` : ""}${x.address ? `, Neighbor: ${x.address}` : ""}`;
      if (isUp(x.state)) {
        established++;
        const since = x.up_since ? Date.parse(x.up_since) : NaN;
        const up = Number.isNaN(since) ? "" : upWords((Math.max(nowMs, atMs) - since) / 1000);
        const isLive = f === activeOf(core) && t === activeOf(other);
        live = live || isLive;
        const detail = up ? `Established: Up ${up}` : "Established";
        out.push({ ...s0, detail, figures, tone: "ok", dashed: false, up: true, live: isLive, tip: `${title}: Established${up ? `, Up ${up}` : ""}${tipFigures}`, ends: ends(detail, "Established") });
      } else {
        const word = x.state ? capFirst(x.state) : "Not Known";
        out.push({ ...s0, detail: `Down: ${word}`, figures, tone: "err", dashed: false, tip: `${title}: ${word}${tipFigures}`, ends: ends(`Down: ${word}`, "Down") });
      }
    }
  const total = out.length;
  if (unknown) return { ...base, lines: ["Not Known: The Sessions Are Not Reported"], tone: "neutral", dashed: true, up: false, live: false, sessions: out, note: { text: "BGP: Not Known", tone: "neutral" } };
  if (none) return { ...base, lines: ["Not Configured: No Sessions, the UE Pools Are Not Announced"], tone: "neutral", dashed: true, up: false, live: false, sessions: out, note: { text: "BGP: Not Configured", tone: "neutral" } };
  const tone: ClusterTone = established > 0 ? "ok" : "err";
  return {
    ...base,
    lines: [`eBGP, Loopback To Loopback: ${established} of ${total} Established`],
    tone,
    dashed: established === 0,
    up: established > 0,
    live,
    sessions: out,
    note: { text: `BGP: ${established} of ${total} Established`, tone },
  };
}

/**
 * links are the pairs' links to each other, all from the packet core (each
 * pair's BGP, then its service link): the BGP sessions with every pair that
 * takes the UE pools (BGP_KINDS, or any pair the model has sessions for), the
 * ePDG's S2b and SWx, and the core's ownership of EasyDNS (its API) with the
 * zone feed EasyDNS reads (GET /link/dns). A service link is working when
 * both of its pairs serve; the diagram writes it under the pair's header.
 */
export function clusterLinks(pairs: ClusterPairView[], sessions?: ClusterBGPSession[] | null, nowMs = Date.now(), atMs = 0): ClusterLinkView[] {
  const by = Object.fromEntries(pairs.map((p) => [p.kind, p])) as Record<ClusterKind, ClusterPairView>;
  const core = by.core;
  const ss = sessions === null || sessions === undefined ? undefined : sessions;
  const tone = (other: ClusterPairView): { tone: ClusterTone; dashed: boolean; up: boolean } => {
    if (other.state === "down" || core.state === "down") return { tone: "err", dashed: true, up: false };
    if (serving(other) && serving(core)) return { tone: "ok", dashed: false, up: true };
    return { tone: "neutral", dashed: true, up: false };
  };
  const service = (key: string, to: ClusterKind, title: string, lines: string[], note: string, t: { tone: ClusterTone; dashed: boolean; up: boolean }): ClusterLinkView => ({
    key,
    bgp: false,
    from: "core",
    to,
    title,
    lines,
    ...t,
    live: false,
    sessions: [],
    note: { text: note, tone: t.tone },
    pulseKey: "",
  });
  const out: ClusterLinkView[] = [];
  for (const kind of CLUSTER_KINDS) {
    if (kind === "core") continue;
    const other = by[kind];
    if (BGP_KINDS.includes(kind) || (ss ?? []).some((x) => x.from.pair === "core" && x.to.pair === kind)) out.push(bgpLink(core, other, ss, nowMs, atMs));
    const t = tone(other);
    const state = t.up ? "Up" : t.tone === "err" ? "Down" : "Not Known";
    const absent = other.state === "absent";
    if (kind === "epdg")
      out.push(
        absent
          ? service("epdg", "epdg", "ePDG: Not Set Up", ["Wi-Fi Calling Needs an ePDG"], "Wi-Fi Calling Needs an ePDG", t)
          : service("epdg", "epdg", "ePDG: S2b and SWx To the Core", ["S2b: GTP To the SMF and UPF", `SWx: AAA To the HSS${t.up ? "" : ` (${state})`}`], `S2b and SWx To the Core: ${state}`, t),
      );
    if (kind === "dns")
      out.push(
        absent
          ? service("dns", "dns", "EasyDNS: Not Set Up", ["The Core Serves Its Own Names"], "The Core Serves Its Own Names", t)
          : service("dns", "dns", "EasyDNS: Owned and Fed by the Core", ["Owner: The Core Drives Its API", `Feed: Zones From GET /link/dns${t.up ? "" : ` (${state})`}`], `Owned and Fed by the Core: ${state}`, t),
      );
  }
  return out;
}

/** clusterView is the whole diagram's model: the four pairs, their links and the words around them. */
export function clusterView(m: ClusterModel | null | undefined, nowMs: number, here?: ClusterHere | null): ClusterView {
  const h = here ?? null;
  const raw = pairsOf(m);
  const pairs = raw.map((p) => pairView(p, nowMs, h));
  // Each pair's pulse key: its own last pulse, else when it was read.
  raw.forEach((p, i) => {
    for (const l of pairs[i].lines) if (l.pulseKey === "" && l.tone === "ok") l.pulseKey = p.at ?? "";
  });
  const atMs = m?.at ? Date.parse(m.at) || 0 : 0;
  const links = clusterLinks(pairs, m ? m.bgp : null, nowMs, atMs);
  for (const l of links) {
    if (l.bgp) continue;
    const p = raw.find((x) => x.kind === l.to);
    l.pulseKey = l.up ? (p?.health?.last_pulse ?? p?.at ?? "") : "";
  }
  // Under each pair's header: its BGP with the core (or why it has none), then its other link to the core.
  for (const p of pairs) {
    const mine = links.filter((l) => l.to === p.kind);
    const none = BGP_NONE_NOTE[p.kind];
    p.notes = [...(none && !mine.some((l) => l.bgp) ? [{ text: none, tone: "neutral" as ClusterTone }] : []), ...mine.map((l) => l.note)];
  }
  const reporter = m?.reporter === "a" || m?.reporter === "b" ? m.reporter : "";
  const age = ageWords(m?.at, nowMs);
  const fromCore = raw[0].source !== "none";
  const footer = !m
    ? "Cluster View: Not Available"
    : fromCore
      ? `Cluster View: From ${reporter ? `Core ${nodeTitle(reporter)}` : "the Packet Core"}${age ? `, ${age}` : ""}`
      : `Cluster View: This Node Only${age ? `, ${age}` : ""}`;
  const l3 = raw.some((p) => (p.nodes ?? []).some((n) => !!n.transit));
  const summary = `The EasyCore cluster: ${pairs
    .map((p) => `${p.title} ${p.stateWord}${p.reason ? ` (${p.reason})` : ""}: ${p.nodes.map((n) => `${n.title} ${n.empty ? "none" : n.roleWord}${n.holds ? " holding the floating addresses" : ""}${n.here ? " (this host)" : ""}`).join(", ")}`)
    .join("; ")}. ${links.map((l) => `${l.title}: ${l.bgp ? `${l.lines[0]}${l.sessions.length ? ` (${l.sessions.map((c) => `${c.title} ${c.detail}`).join(", ")})` : ""}` : l.up ? "working" : l.tone === "err" ? "down" : "not known"}`).join("; ")}.`;
  return { pairs, links, reporter, at: m?.at ?? "", footer, transit: l3 ? "L3 Transit: OSPF" : "Service Network", summary, here: h };
}
