// The Service bindings diagram's model: the real bindings (which service
// listens on which host address), grouped by the interface that carries the
// address, with how the address is reached: a /32 on a dummy interface that
// OSPF or BGP announces (L3), or an address on an interface's subnet found
// by ARP (L2). Pure data in, pure data out; the component draws it.

export type Face = "ue" | "core" | "carrier" | "oam" | "internal";

export interface SlotIn {
  id: string;
  component: string;
  purpose: string;
  face: Face;
  address: string;
  addresses?: string[] | null;
  multi: boolean;
  port?: number;
  ports: string;
  proto: string;
  editable: boolean;
  follows?: string;
  inherited: boolean;
  inherit?: string;
  public?: string;
  active: boolean;
}
export interface HostIn {
  interface: string;
  address: string;
  prefix: number;
  family: string;
  up: boolean;
  management: boolean;
  kind?: string;
  gateway?: string;
}
export interface NetIn {
  ue_pools: string[];
  ospf: boolean;
  ospf_areas: string[];
  bgp: boolean;
  bgp_asn?: number;
  bgp_peers: string[];
  transits: string[];
  advertised: { prefix: string; interface?: string; via: string[] }[];
}

/** One service on one address: a bubble in the diagram. */
export interface MapService {
  /** The slot to edit. */
  slot: string;
  /** Unique within the diagram (a DNS slot appears once per address). */
  key: string;
  label: string;
  address: string;
  face: Face;
  ports: string;
  proto: string;
  active: boolean;
  editable: boolean;
  /** Follows the P-CSCF or another slot's address (not set on its own). */
  inherited: boolean;
  /** Other slots that move with this one (IPsec, Cx, RTP). */
  alsoPorts: string[];
  pub?: string;
}

export type Reach = "l3" | "l2" | "missing";

export interface MapGroup {
  key: string;
  /** The interface carrying the addresses; "" when none does. */
  interface: string;
  kind: string;
  reach: Reach;
  up: boolean;
  management: boolean;
  /** The subnet an L2 group sits on (masked), or "" in L3. */
  subnet: string;
  gateway: string;
  /** In L3: the protocols that announce the group's /32s. */
  announcedVia: string[];
  services: MapService[];
}

export interface ServiceMap {
  mode: "l3" | "l2";
  groups: MapGroup[];
  /** Services that listen on this host only (loopback). */
  internal: MapService[];
  net: NetIn;
  /** Routing protocols in use, for the legend. */
  protocols: string[];
}

/** shortLabel is the name a service wears in the diagram. */
export function shortLabel(s: Pick<SlotIn, "id" | "component" | "purpose">): string {
  const fixed: Record<string, string> = {
    pcscf: "P-CSCF",
    "pcscf.rx": "Rx",
    "pcscf.n5": "N5",
    media: "media",
    dns: "DNS",
    ut: "XCAP (Ut)",
    mms: "MMS (MM1)",
    "pstn.media": "PSTN media",
    webui: "web UI",
    icscf: "I-CSCF",
    scscf: "S-CSCF",
    hss: "HSS",
    tas: "TAS",
    smsc: "SMSC",
    "pstn.ims": "PSTN gateway",
  };
  if (fixed[s.id]) return fixed[s.id];
  if (s.id.startsWith("trunk:")) return "trunk " + s.id.slice("trunk:".length);
  return s.component;
}

const v4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/;
function ip(a: string): number | null {
  const m = v4.exec(a);
  if (!m) return null;
  const o = m.slice(1).map(Number);
  return o.some((n) => n > 255) ? null : ((o[0] << 24) >>> 0) + (o[1] << 16) + (o[2] << 8) + o[3];
}

/** cidrContains says whether an IPv4 CIDR holds an address. */
export function cidrContains(cidr: string, addr: string): boolean {
  const [net, len] = cidr.split("/");
  const n = ip(net);
  const a = ip(addr);
  if (n === null || a === null || !/^\d{1,2}$/.test(len ?? "")) return false;
  const bits = Number(len);
  if (bits > 32) return false;
  const mask = bits === 0 ? 0 : (0xffffffff << (32 - bits)) >>> 0;
  return ((n & mask) >>> 0) === ((a & mask) >>> 0);
}

function masked(addr: string, prefix: number): string {
  const n = ip(addr);
  if (n === null) return "";
  const mask = prefix === 0 ? 0 : (0xffffffff << (32 - prefix)) >>> 0;
  const m = (n & mask) >>> 0;
  return `${[(m >>> 24) & 255, (m >>> 16) & 255, (m >>> 8) & 255, m & 255].join(".")}/${prefix}`;
}

const isLoopback = (a: string) => a.startsWith("127.") || a === "::1";

function slotAddrs(s: SlotIn): string[] {
  return s.multi ? (s.addresses ?? []) : s.address ? [s.address] : [];
}

/** buildServiceMap groups the bindings by the interface that carries each address. */
export function buildServiceMap(slots: SlotIn[], hosts: HostIn[], net: NetIn): ServiceMap {
  const byAddr = new Map(hosts.map((h) => [h.address, h]));
  const kids = (id: string) => slots.filter((s) => s.follows === id);
  const groups = new Map<string, MapGroup>();
  const internal: MapService[] = [];

  const svc = (s: SlotIn, address: string): MapService => ({
    slot: s.id,
    key: s.id + "@" + address,
    label: shortLabel(s),
    address,
    face: s.face,
    ports: s.ports,
    proto: s.proto,
    active: s.active,
    editable: s.editable,
    inherited: s.inherited,
    alsoPorts: kids(s.id).map((k) => `${shortLabel(k)} ${k.ports}`),
    pub: s.public || undefined,
  });

  for (const s of slots) {
    if (s.follows) continue;
    for (const a of slotAddrs(s)) {
      const h = byAddr.get(a);
      if (isLoopback(a) && s.face === "internal" && !s.editable) {
        internal.push(svc(s, a));
        continue;
      }
      const key = h ? h.interface : "";
      let g = groups.get(key);
      if (!g) {
        const kind = h?.kind ?? "";
        g = {
          key: key || "(missing)",
          interface: key,
          kind,
          reach: h ? "l2" : "missing",
          up: h?.up ?? false,
          management: h?.management ?? false,
          subnet: "",
          gateway: h?.gateway ?? "",
          announcedVia: [],
          services: [],
        };
        groups.set(key, g);
      }
      g.services.push(svc(s, a));
    }
  }

  // How each group is reached.
  for (const g of groups.values()) {
    if (g.reach === "missing") continue;
    const own = hosts.filter((h) => h.interface === g.interface && h.family === "ipv4");
    const slash32 = own.length > 0 && g.services.every((x) => own.find((h) => h.address === x.address)?.prefix === 32);
    if (g.kind === "dummy" || slash32) {
      g.reach = "l3";
      const via = new Set<string>();
      for (const adv of net.advertised)
        if (g.services.some((x) => cidrContains(adv.prefix, x.address))) adv.via.forEach((v) => via.add(v));
      g.announcedVia = [...via].sort();
    } else {
      const h = own.find((x) => g.services.some((s) => s.address === x.address)) ?? own[0];
      g.subnet = h ? masked(h.address, h.prefix) : "";
    }
  }

  const list = [...groups.values()].sort((a, b) => {
    const rank = (g: MapGroup) => (g.reach === "l3" ? 0 : g.reach === "l2" ? 1 : 2);
    return rank(a) - rank(b) || a.interface.localeCompare(b.interface);
  });
  const mode = list.some((g) => g.reach === "l3") ? "l3" : "l2";
  const protocols = [net.ospf ? "OSPF" : "", net.bgp ? "BGP" : ""].filter(Boolean);
  return { mode, groups: list, internal, net, protocols };
}

/** A pill to place: its width and a key. */
export interface PillIn {
  key: string;
  w: number;
}
export interface PillPos {
  key: string;
  x: number;
  y: number;
  w: number;
}

/** flowPills places pills left to right inside [x0, x1], wrapping to a new
 * row when one doesn't fit. Returns the positions and the height used. */
export function flowPills(
  items: PillIn[],
  x0: number,
  x1: number,
  y: number,
  rowH = 28,
  gap = 6,
): { pos: PillPos[]; h: number } {
  const pos: PillPos[] = [];
  let x = x0;
  let yy = y;
  for (const it of items) {
    const w = Math.min(it.w, x1 - x0);
    if (x + w > x1 && x > x0) {
      x = x0;
      yy += rowH;
    }
    pos.push({ key: it.key, x, y: yy, w });
    x += w + gap;
  }
  return { pos, h: items.length ? yy - y + rowH - 6 : 0 };
}

/** textWidth estimates the width of a label in the diagram's fonts. */
export function textWidth(s: string, mono = false): number {
  if (mono) return s.length * 7.9;
  let w = 0;
  for (const c of s) w += /[A-Z0-9]/.test(c) ? 7.8 : /[ .·]/.test(c) ? 3.6 : 6.3;
  return w;
}

/** altText describes the diagram for people who can't see it. */
export function altText(m: ServiceMap): string {
  const lines: string[] = [];
  lines.push(
    m.mode === "l3"
      ? "Routed layout: service addresses are /32s on a dummy interface, announced by " +
          (m.protocols.length ? m.protocols.join(" and ") : "no routing protocol yet") +
          "."
      : "Flat layout: services use addresses on the subnet of an interface, found by ARP.",
  );
  for (const g of m.groups) {
    const where = g.interface ? `Interface ${g.interface}` : "Not on this host";
    const how =
      g.reach === "l3"
        ? `routed /32s, ${g.announcedVia.length ? "announced by " + g.announcedVia.join(" and ") : "not announced"}`
        : g.reach === "l2"
          ? `subnet ${g.subnet}${g.gateway ? ", gateway " + g.gateway : ""}`
          : "address missing from the host";
    lines.push(`${where} (${how}): ${g.services.map((s) => `${s.label} ${s.address}`).join(", ")}.`);
  }
  if (m.net.ue_pools.length) lines.push(`UE pools: ${m.net.ue_pools.join(", ")}.`);
  return lines.join(" ");
}
