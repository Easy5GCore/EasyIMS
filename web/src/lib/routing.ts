// The Dynamic routing tab's pure logic: state colours, problem hints, the
// plain-language summary, the advertise checklist and secret names. Mirrors
// internal/network (routing.go, routing_status.go); tested by npm test.
import type { Schemas } from "./api";

type Model = Schemas["NetworkModel"];
type Routing = Schemas["NetworkRouting"];
type Binding = Schemas["NetworkBinding"];
type Advertised = Schemas["NetworkAdvertised"];

export type Tone = "ok" | "warn" | "err" | "neutral";

/** stateTone colours a neighbor state as the plan's §9.4 says: Full and
 * Established green; on the way up amber; Idle, Down and a tripped
 * max-prefix red. */
export function stateTone(state: string): Tone {
  const s = state.toLowerCase();
  if (s.startsWith("full") || s === "established" || s === "up") return "ok";
  if (/^(init|2-way|twoway|exstart|exchange|loading|active|connect|opensent|openconfirm|attempt|init)/.test(s)) return "warn";
  if (/^(idle|down|deleted|adminshut|pfxct)/.test(s) || s.includes("admin")) return "err";
  return "neutral";
}

/** neighborHint turns FRR's last reset reason (BGP) or a stuck state into
 * what to check. */
export function neighborHint(protocol: string, state: string, reason?: string, ctx?: OSPFContext): string {
  const r = (reason ?? "").toLowerCase();
  const s = state.toLowerCase();
  // While BGP can't even open TCP, the last reset reason is history; a
  // TCP-MD5 password mismatch looks exactly like this (the segments are
  // dropped silently), so it is named here (seen live in the lab, L8).
  if (protocol === "bgp" && (s === "active" || s === "connect"))
    return "No TCP session to port 179: check the address, the password on both ends (a mismatch drops the connection silently), the neighbor's configuration and the firewalls between.";
  if (r.includes("prefix count")) return "The neighbor sent more routes than the max-prefix limit; the session stays down until the retry time or a soft reset.";
  if (r.includes("password") || r.includes("md5") || r.includes("tcp-ao")) return "Check the password on both ends.";
  if (r.includes("hold timer")) return "Keepalives stopped arriving: check the link and the neighbor.";
  if (r.includes("bfd")) return "BFD saw the path fail.";
  if (r.includes("peer closed") || r.includes("notification received")) return "The neighbor closed the session; its logs say why.";
  if (r.includes("admin") && r.includes("shutdown")) return "The session is shut down in the settings.";
  if (r.includes("remote as") || r.includes("bad peer as") || r.includes("open message error")) return "Check the AS numbers on both ends.";
  if (protocol === "bgp" && s === "idle" && !r) return "Not trying yet (the neighbor isn't reachable, or the session is shut down).";
  if (protocol === "ospf") {
    // FRR writes the state as "State/Role" ("2-Way/DROther").
    const role = (ctx?.role && ctx.role !== "-" ? ctx.role : (state.split("/")[1] ?? "")).trim();
    if (s.startsWith("exstart") || s.startsWith("exchange")) {
      const ours = ctx?.iface && ctx.mtu ? ` Our ${ctx.iface} has MTU ${ctx.mtu}; the neighbor's must be the same.` : "";
      return `Stuck exchanging databases: almost always an MTU mismatch, because the larger side's database description packets don't fit through the smaller side.${ours}`;
    }
    if (s.startsWith("init"))
      return "We hear its hellos but it doesn't hear ours (or lists another router): check the area, link type, timers and authentication on both ends, and that nothing filters OSPF (IP protocol 89, multicast 224.0.0.5) towards it.";
    if (s.startsWith("down")) return "Hellos don't match: check the area, link type, timers and authentication on both ends.";
    if (s.startsWith("2-way") || s.startsWith("twoway")) {
      if (role.toLowerCase() === "drother")
        return "Normal on a broadcast network: two routers that are neither DR nor BDR stay 2-Way with each other and only form full adjacencies with the DR and BDR.";
      return "Hellos are fine in both directions but no adjacency forms: on a broadcast link one side must be DR or BDR (check the priorities), or use point-to-point on both ends of a two-router link.";
    }
    if (s.startsWith("loading"))
      return "Waiting for the neighbor's routes: if it stays here, link-state data doesn't get through (an MTU problem again, or a packet filter).";
  }
  return reason ?? "";
}

/** OSPFContext is what the status page knows about an OSPF neighbor, to
 * make its hint specific. */
export interface OSPFContext {
  /** The interface the neighbor is on, and its MTU as OSPF sees it. */
  iface?: string;
  mtu?: number;
  /** The neighbor's role on the link (DR, Backup, DROther). */
  role?: string;
}

/** ospfStuck says the neighbor sits in ExStart or Exchange, the states an
 * MTU mismatch keeps it in (where the MTU test is offered). */
export function ospfStuck(state: string): boolean {
  const s = state.toLowerCase();
  return s.startsWith("exstart") || s.startsWith("exchange");
}

/** fmtUptime shows milliseconds as 3d 4h, 5h 12m, 4m 10s or 12s. */
export function fmtUptime(ms: number): string {
  if (!ms || ms < 0) return "—";
  const s = Math.floor(ms / 1000);
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  if (d) return `${d}d ${h}h`;
  if (h) return `${h}h ${m}m`;
  if (m) return `${m}m ${s % 60}s`;
  return `${s}s`;
}

/** secretName is the secret-store name of a key or password, as
 * agentapi.RoutingSecretName makes it. */
export function secretName(kind: "ospf" | "bgp", id: string): string {
  return `network.routing.${kind}.${id.trim().replace(/[:%/]/g, "-")}`;
}

/** secretTarget finds what a secret name belongs to in the routing
 * settings (for the Secrets page's Rotate link). */
export function secretTarget(
  r: Routing | undefined,
  name: string,
): { kind: "ospf"; index: number; iface: string } | { kind: "bgp"; index: number; address: string } | null {
  if (!r) return null;
  const t = r.transits.findIndex((x) => x.ospf && secretName("ospf", x.interface) === name);
  if (t >= 0) return { kind: "ospf", index: t, iface: r.transits[t].interface };
  const n = (r.bgp?.neighbors ?? []).findIndex((x) => secretName("bgp", x.address) === name);
  if (n >= 0) return { kind: "bgp", index: n, address: r.bgp!.neighbors[n].address };
  return null;
}

/** generateKey makes a random key for OSPF (or a BGP password): 32
 * characters from an alphabet both ends can type, ~190 bits. */
export function generateKey(len = 32): string {
  const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789";
  const out: string[] = [];
  const buf = new Uint8Array(len * 2);
  while (out.length < len) {
    crypto.getRandomValues(buf);
    for (const b of buf) {
      // Rejection sampling keeps every character equally likely.
      if (b < 256 - (256 % alphabet.length) && out.length < len) out.push(alphabet[b % alphabet.length]);
    }
  }
  return out.join("");
}

export const presetLabel: Record<Schemas["NetworkImportPolicy"]["preset"], string> = {
  all: "Everything",
  "default-and-ue-pools": "Default route and UE pools",
  "default-only": "Default route only",
  "ue-pools": "UE pools only",
  none: "Nothing (only announce)",
  custom: "Custom list",
};

/** isEBGP reports whether a session is external (different AS). */
export const isEBGP = (local: number, remote: number) => local !== remote;

/** summary is the plain-language line for the review (plan §9.3 step 5). */
export function summary(r: Routing | undefined): string {
  if (!r) return "Dynamic routing off.";
  const parts: string[] = [];
  const ospf = r.transits.filter((t) => t.ospf);
  if (r.ospf && ospf.length)
    parts.push(
      "OSPF on " +
        ospf.map((t) => `${t.interface} area ${t.ospf!.area === "0.0.0.0" ? "0" : t.ospf!.area}`).join(", "),
    );
  for (const n of r.bgp?.neighbors ?? [])
    parts.push(`BGP to ${n.address || "?"} AS ${n.remote_asn || "?"}${n.shutdown ? " (shut down)" : ""}`);
  if (r.advertise.length) parts.push("announce " + r.advertise.map((a) => a.prefix).join(", "));
  else parts.push("announce nothing");
  let learn = "learn " + presetLabel[r.import.preset].toLowerCase();
  const never = [...(r.import.reject_ue_pools ? ["the UE pools"] : []), ...(r.import.reject ?? [])];
  if (never.length && r.import.preset !== "none") learn += " except " + never.join(", ");
  parts.push(learn);
  return parts.join("; ") + ".";
}

// ----- addresses -----

/** parse4 reads an IPv4 address as a number, or null. */
export function parse4(s: string): number | null {
  const p = s.trim().split(".");
  if (p.length !== 4) return null;
  let n = 0;
  for (const x of p) {
    if (!/^\d{1,3}$/.test(x) || Number(x) > 255) return null;
    n = n * 256 + Number(x);
  }
  return n >>> 0;
}

/** prefix4 reads "a.b.c.d/n" as network number and length (host bits
 * cleared), or null. */
export function prefix4(cidr: string): { net: number; bits: number } | null {
  const [a, b] = cidr.split("/");
  const n = parse4(a ?? "");
  const bits = b === undefined ? 32 : Number(b);
  if (n === null || !Number.isInteger(bits) || bits < 0 || bits > 32) return null;
  const mask = bits === 0 ? 0 : (~0 << (32 - bits)) >>> 0;
  return { net: (n & mask) >>> 0, bits };
}

const fmt4 = (n: number) => [24, 16, 8, 0].map((s) => (n >>> s) & 255).join(".");

/** masked returns the network of a CIDR address ("10.0.0.5/24" → "10.0.0.0/24"). */
export function masked(cidr: string): string {
  const p = prefix4(cidr);
  return p ? `${fmt4(p.net)}/${p.bits}` : cidr;
}

/** overlaps reports whether two IPv4 prefixes share addresses. */
export function overlaps(a: string, b: string): boolean {
  const x = prefix4(a);
  const y = prefix4(b);
  if (!x || !y) return false;
  const bits = Math.min(x.bits, y.bits);
  const mask = bits === 0 ? 0 : (~0 << (32 - bits)) >>> 0;
  return ((x.net & mask) >>> 0) === ((y.net & mask) >>> 0);
}

/** AdvertiseOption is one row of the wizard's Advertise checklist. */
export interface AdvertiseOption {
  prefix: string;
  kind: Advertised["kind"];
  interface: string;
  group: "service" | "subnet";
  /** What uses the address (service bindings). */
  usedBy: string[];
  /** Pre-ticked: a service address that bindings use beyond loopback. */
  suggested: boolean;
  /** Why it can't be advertised, when it can't. */
  disabled?: string;
}

/** advertiseOptions builds the checklist from the model and the service
 * bindings (plan §9.3 step 3): service addresses on dummy interfaces,
 * then the subnets of the other interfaces. Transits, the management
 * subnet, loopback and UE pools are shown disabled with the reason. */
export function advertiseOptions(model: Model, bindings: Binding[], transits: string[]): AdvertiseOption[] {
  const mgmt = model.firewall?.mgmt_sources ?? [];
  const pools = [
    ...model.routes.filter((r) => r.purpose === "ue_pool").map((r) => r.destination),
    ...(model.firewall?.ue_pools ?? []),
  ];
  const out: AdvertiseOption[] = [];
  const seen = new Set<string>();
  for (const f of model.interfaces) {
    if (!f.enabled) continue;
    for (const a of f.addresses) {
      if (!prefix4(a)) continue; // IPv6 comes with phase R3's v6 transits
      const service = f.kind === "dummy";
      const addr = a.split("/")[0];
      const prefix = service ? `${addr}/32` : masked(a);
      if (seen.has(prefix)) continue;
      seen.add(prefix);
      const usedBy = bindings.filter((b) => b.address === addr).map((b) => b.used_by);
      const o: AdvertiseOption = {
        prefix,
        kind: service ? "service-address" : "interface-subnet",
        interface: f.name,
        group: service ? "service" : "subnet",
        usedBy: [...new Set(usedBy)],
        suggested: service && bindings.some((b) => b.address === addr && b.from !== "local" && b.from !== ""),
      };
      if (overlaps(prefix, "127.0.0.0/8")) o.disabled = "host-local, never leaves this host";
      else if (transits.includes(f.name)) o.disabled = "a transit link: the neighbors already reach it";
      else if (mgmt.some((m) => overlaps(m, prefix))) o.disabled = "the management network: advertise it only if you mean to (add it as a custom prefix)";
      else if (pools.some((p) => overlaps(p, prefix))) o.disabled = "UE pools live on the packet core; learn them instead";
      if (o.disabled) o.suggested = false;
      out.push(o);
    }
  }
  out.sort((a, b) => (a.group === b.group ? 0 : a.group === "service" ? -1 : 1));
  return out;
}

/** candidateDefaults is a fresh routing section for the wizard. */
export function newRouting(routerID: string): Routing {
  return {
    router_id: routerID,
    transits: [],
    advertise: [],
    import: { preset: "all", accept: [], prefer_learned_default: false },
    bfd: { multiplier: 3, rx_ms: 300, tx_ms: 300 },
    advanced: "",
  };
}

/** transitBadge is the Interfaces tab's label for a transit link:
 * "transit · OSPF/BGP" with the protocols that use it (OSPF on the link, a
 * BGP neighbor on one of its subnets). */
export function transitBadge(model: Model, iface: string): string | null {
  const r = model.routing;
  const t = r?.transits.find((x) => x.interface === iface);
  if (!r || !t) return null;
  const f = model.interfaces.find((x) => x.name === iface);
  const bgp = (r.bgp?.neighbors ?? []).some((n) => (f?.addresses ?? []).some((a) => overlaps(masked(a), `${n.address}/32`)));
  const protos = [t.ospf && r.ospf ? "OSPF" : "", bgp ? "BGP" : ""].filter(Boolean);
  return protos.length ? `transit · ${protos.join("/")}` : "transit";
}
