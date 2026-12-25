// Diagrams for the networking requirements of the packet core page: what
// must happen on the network, drawn with this installation's own values
// (addresses, pools, the BGP neighbor) and placeholders (<like this>) where
// EasyIMS doesn't know the value. The styling follows the docs' SVGs
// (web/src/docs/img): theme colours through the --color-* variables, solid
// arrows for requests, dashed for the way back.
import type { ReactNode } from "react";
import { type Schemas } from "@/lib/api";
import { CoreNeighborsList } from "./CoreNeighbors";

type State = Schemas["CoreState"];

type Tone = "ims" | "core" | "ue" | "dns" | "ext";

const toneStyle: Record<Tone, { fill: string; stroke: string }> = {
  ims: { fill: "var(--color-accent-soft)", stroke: "var(--color-accent)" },
  core: { fill: "var(--color-violet-soft)", stroke: "var(--color-violet)" },
  ue: { fill: "var(--color-info-soft)", stroke: "var(--color-info)" },
  dns: { fill: "var(--color-warn-soft)", stroke: "var(--color-warn)" },
  ext: { fill: "var(--color-surface-2)", stroke: "var(--color-line-strong)" },
};

const chipStyle = {
  ok: { fill: "var(--color-ok-soft)", stroke: "var(--color-ok)" },
  warn: { fill: "var(--color-warn-soft)", stroke: "var(--color-warn)" },
  err: { fill: "var(--color-err-soft)", stroke: "var(--color-err)" },
  neutral: { fill: "var(--color-surface-2)", stroke: "var(--color-line-strong)" },
};

interface N {
  id: string;
  x: number; // centre
  y: number;
  w?: number;
  h?: number;
  tone: Tone;
  title: string;
  lines?: string[];
}

interface L {
  a: string;
  b: string;
  label?: string | string[];
  dashed?: boolean;
  both?: boolean;
  /** Shifts a parallel line sideways: negative is up/left. */
  off?: number;
  /** Where the label goes relative to the line. */
  at?: "above" | "below";
}

interface Chip {
  x: number; // left
  y: number; // centre
  text: string;
  tone?: keyof typeof chipStyle;
}

interface Panel {
  y: number;
  h: number;
  title: string;
  active?: boolean;
}

interface Spec {
  key: string;
  title: string;
  desc: string;
  h: number;
  panels?: Panel[];
  nodes: N[];
  links: L[];
  chips?: Chip[];
  notes?: { x: number; y: number; text: string; anchor?: "start" | "middle" }[];
}

const W = 960;

/** clip is where the line from a node's centre towards another node leaves
 * the node's box. */
function clip(
  n: N,
  s: { w: number; h: number },
  to: N,
): [number, number] {
  const dx = to.x - n.x;
  const dy = to.y - n.y;
  const t = Math.min(
    dx === 0 ? Infinity : s.w / 2 / Math.abs(dx),
    dy === 0 ? Infinity : s.h / 2 / Math.abs(dy),
  );
  return [n.x + dx * t, n.y + dy * t];
}

/** fit shortens a value to what fits in a box. */
const fit = (s: string, max: number) =>
  s.length > max ? s.slice(0, max - 1) + "…" : s;

function Diagram({ spec }: { spec: Spec }) {
  const nodes = new Map(spec.nodes.map((n) => [n.id, n]));
  const arrow = `pcd-${spec.key}-arrow`;
  const size = (n: N) => ({ w: n.w ?? 180, h: n.h ?? 70 });
  return (
    <svg
      viewBox={`0 0 ${W} ${spec.h}`}
      role="img"
      aria-label={spec.title}
      className="w-full rounded-md border border-line bg-surface"
      fontFamily="inherit"
    >
      <title>{spec.title}</title>
      <desc>{spec.desc}</desc>
      <defs>
        <marker
          id={arrow}
          viewBox="0 0 10 10"
          refX="9"
          refY="5"
          markerWidth="7"
          markerHeight="7"
          orient="auto-start-reverse"
        >
          <path d="M0,0 L10,5 L0,10 z" fill="var(--color-fg-muted)" />
        </marker>
      </defs>
      {spec.panels?.map((p) => (
        <g key={p.title}>
          <rect
            x="10"
            y={p.y}
            width={W - 20}
            height={p.h}
            rx="10"
            fill="var(--color-bg)"
            stroke={p.active ? "var(--color-accent)" : "var(--color-line)"}
            strokeWidth={p.active ? 1.5 : 1}
          />
          <text
            x="28"
            y={p.y + 24}
            fontSize="13"
            fontWeight="600"
            fill="var(--color-fg)"
          >
            {p.title}
          </text>
        </g>
      ))}
      {spec.links.map((l, i) => {
        const a = nodes.get(l.a)!;
        const b = nodes.get(l.b)!;
        const sa = size(a);
        const sb = size(b);
        const off = l.off ?? 0;
        let x1: number, y1: number, x2: number, y2: number;
        let lx: number, ly: number, anchor: "middle" | "start" = "middle";
        const lines = Array.isArray(l.label) ? l.label : l.label ? [l.label] : [];
        if (Math.abs(a.y - b.y) < 4) {
          const dir = b.x > a.x ? 1 : -1;
          x1 = a.x + (dir * sa.w) / 2;
          x2 = b.x - (dir * sb.w) / 2;
          y1 = y2 = a.y + off;
          lx = (x1 + x2) / 2;
          ly = l.at === "below" || (!l.at && off > 0) ? y1 + 15 : y1 - 6 - (lines.length - 1) * 13;
        } else if (Math.abs(a.x - b.x) >= 4) {
          // Diagonal: from edge to edge along the line between the centres.
          const p1 = clip(a, sa, b);
          const p2 = clip(b, sb, a);
          [x1, y1, x2, y2] = [p1[0], p1[1], p2[0], p2[1]];
          lx = (x1 + x2) / 2;
          ly = (y1 + y2) / 2 - 6 - (lines.length - 1) * 13;
        } else {
          const dir = b.y > a.y ? 1 : -1;
          y1 = a.y + (dir * sa.h) / 2;
          y2 = b.y - (dir * sb.h) / 2;
          x1 = x2 = a.x + off;
          lx = x1 + 8;
          ly = (y1 + y2) / 2 - ((lines.length - 1) * 13) / 2 + 4;
          anchor = "start";
        }
        return (
          <g key={i}>
            <line
              x1={x1}
              y1={y1}
              x2={x2}
              y2={y2}
              stroke="var(--color-fg-muted)"
              strokeWidth="1.5"
              strokeDasharray={l.dashed ? "4 3" : undefined}
              markerEnd={`url(#${arrow})`}
              markerStart={l.both ? `url(#${arrow})` : undefined}
            />
            {lines.map((t, j) => (
              <text
                key={j}
                x={lx}
                y={ly + j * 13}
                fontSize="11"
                textAnchor={anchor}
                fill={j === 0 ? "var(--color-fg)" : "var(--color-fg-muted)"}
              >
                {t}
              </text>
            ))}
          </g>
        );
      })}
      {spec.nodes.map((n) => {
        const { w, h } = size(n);
        const st = toneStyle[n.tone];
        const ls = n.lines ?? [];
        const top = n.y - ((ls.length) * 14) / 2 - 2;
        return (
          <g key={n.id} textAnchor="middle">
            <rect
              x={n.x - w / 2}
              y={n.y - h / 2}
              width={w}
              height={h}
              rx="8"
              fill={st.fill}
              stroke={st.stroke}
              strokeWidth="1.5"
            />
            <text
              x={n.x}
              y={ls.length ? top + 4 : n.y + 5}
              fontSize="13"
              fontWeight="600"
              fill="var(--color-fg)"
            >
              {fit(n.title, Math.floor(w / 7.4))}
            </text>
            {ls.map((t, i) => (
              <text
                key={i}
                x={n.x}
                y={top + 22 + i * 14}
                fontSize="11"
                fill="var(--color-fg-muted)"
              >
                {fit(t, Math.floor(w / 5.7))}
              </text>
            ))}
          </g>
        );
      })}
      {spec.chips?.map((c) => {
        const st = chipStyle[c.tone ?? "neutral"];
        const w = c.text.length * 6 + 18;
        return (
          <g key={c.text + c.x}>
            <rect
              x={c.x}
              y={c.y - 11}
              width={w}
              height={22}
              rx="11"
              fill={st.fill}
              stroke={st.stroke}
            />
            <text
              x={c.x + w / 2}
              y={c.y + 4}
              fontSize="11"
              textAnchor="middle"
              fill="var(--color-fg)"
            >
              {c.text}
            </text>
          </g>
        );
      })}
      {spec.notes?.map((t, i) => (
        <text
          key={i}
          x={t.x}
          y={t.y}
          fontSize="11.5"
          textAnchor={t.anchor ?? "start"}
          fill="var(--color-fg-muted)"
        >
          {t.text}
        </text>
      ))}
    </svg>
  );
}

// ---- the values the diagrams are filled in with ----

function vals(d: State) {
  const s = d.site;
  const pools = d.ue_pools;
  const pool = pools[0] ?? "<UE IMS pool>";
  return {
    s,
    pool,
    poolText: pools.length > 1 ? `${pool} +${pools.length - 1}` : pool,
    pcscf: s.pcscf_ip || "<P-CSCF address>",
    media: s.media_ip || "<media address>",
    domain: s.domain,
    pcrfIp: s.rx_peer_ip || "<PCRF address>",
    scp: s.scp.startsWith(":") ? "<SCP address>:" + s.scp.slice(1) : s.scp,
  };
}

function routingSpec(d: State): Spec {
  const v = vals(d);
  const r = d.ue_routing;
  const bgp = r.neighbors[0];
  const learned = r.pools.some(
    (p) => p.live === "bgp" || p.source.startsWith("learned"),
  );
  const staticGw = r.pools.find((p) => p.static)?.static;
  const state = !bgp
    ? { text: "no BGP neighbor configured here", tone: "neutral" as const }
    : bgp.state === "Established"
      ? { text: `BGP ${bgp.address}: established`, tone: "ok" as const }
      : {
          text: `BGP ${bgp.address}: ${bgp.state ? bgp.state.toLowerCase() : "state unknown"}`,
          tone: "err" as const,
        };
  const live = r.pools.find((p) => p.live !== "none");
  return {
    key: "routing",
    title: "Routing between the UE pool and EasyIMS, without NAT",
    desc: `Two ways to route ${v.poolText} to EasyIMS and the P-CSCF ${v.pcscf} and media ${v.media} back to the core, with no address translation: static routes, or a BGP session in which the core announces the UE pools to EasyIMS.`,
    h: 440,
    panels: [
      {
        y: 10,
        h: 200,
        title: "A. Static routes" + (!learned ? "  (configured here)" : ""),
        active: !learned,
      },
      {
        y: 224,
        h: 206,
        title: "B. BGP: the core announces the UE pools" + (learned || bgp ? "  (a neighbor is configured here)" : ""),
        active: learned,
      },
    ],
    nodes: [
      { id: "a-ims", x: 120, y: 100, tone: "ims", title: "EasyIMS", lines: ["P-CSCF " + v.pcscf, "media " + v.media] },
      { id: "a-core", x: 480, y: 100, tone: "core", title: "Core: UPF / PGW-U", lines: ["N6/SGi " + (staticGw ?? "<UPF address>"), "forwards, no masquerade"] },
      { id: "a-ue", x: 840, y: 100, w: 170, tone: "ue", title: "Phones", lines: ["UE IMS pool", v.poolText] },
      { id: "b-ims", x: 120, y: 322, tone: "ims", title: "EasyIMS (FRR)", lines: ["AS " + (r.asn || "<EasyIMS AS>"), "import: UE pools only"] },
      { id: "b-core", x: 480, y: 322, tone: "core", title: "Core host (FRR)", lines: ["AS " + (bgp?.remote_asn || "<core AS>"), bgp ? "neighbor " + bgp.address : "BGP neighbor"] },
      { id: "b-ue", x: 840, y: 322, w: 170, tone: "ue", title: "Phones", lines: ["UE IMS pool", v.poolText] },
    ],
    links: [
      { a: "a-ims", b: "a-core", label: ["route " + fit(v.poolText, 20), "via " + (staticGw ?? "<UPF N6/SGi address>")], off: -14 },
      { a: "a-core", b: "a-ims", label: ["route back: " + v.pcscf, "and " + v.media], dashed: true, off: 18 },
      { a: "a-core", b: "a-ue", label: "GTP-U tunnel (N3/S1-U)", both: true },
      { a: "b-core", b: "b-ims", label: ["BGP announces", fit(v.poolText, 24)], off: -14 },
      { a: "b-ims", b: "b-core", label: ["announces " + v.pcscf + "/32", "and " + v.media + "/32 (or OSPF)"], dashed: true, off: 18 },
      { a: "b-core", b: "b-ue", label: "GTP-U tunnel (N3/S1-U)", both: true },
    ],
    chips: [
      { x: 28, y: 176, text: "no NAT on this path", tone: "ok" },
      { x: 28, y: 400, text: state.text, tone: state.tone },
      ...(live
        ? [{ x: 28 + state.text.length * 6 + 40, y: 400, text: `${live.pool}: ${live.live}${live.via ? " via " + live.via : ""}`, tone: (live.live === "none" ? "err" : "ok") as "ok" | "err" }]
        : [{ x: 28 + state.text.length * 6 + 40, y: 400, text: "no route to the pool yet", tone: "warn" as const }]),
    ],
    notes: [
      { x: 250, y: 192, text: "Unless EasyIMS and the core share a subnet, the core or a router also needs the return route." },
    ],
  };
}

function pcscfSpec(d: State): Spec {
  const v = vals(d);
  const dns = d.dns.servers[0] ?? "<EasyIMS DNS address>";
  return {
    key: "pcscf",
    title: "How a phone learns the P-CSCF address",
    desc: `The SMF hands the P-CSCF address ${v.pcscf} to the phone in the protocol configuration options of the ims session; the phone then registers there. A phone without an address in the options could resolve pcscf.${v.domain} through DNS instead.`,
    h: 400,
    panels: [
      { y: 10, h: 190, title: "Normal: the SMF/PGW-C puts the address in the PCO of the ims session", active: true },
      { y: 212, h: 178, title: "Alternative: the phone resolves a name (when the core hands out none)" },
    ],
    nodes: [
      { id: "ue", x: 120, y: 110, w: 170, tone: "ue", title: "Phone", lines: ["ims APN, UE pool", v.poolText] },
      { id: "smf", x: 480, y: 110, tone: "core", title: "SMF / PGW-C", lines: ["smf.yaml p-cscf:", v.pcscf] },
      { id: "ims", x: 840, y: 110, tone: "ims", title: "EasyIMS P-CSCF", lines: [v.pcscf, "SIP 5060 / IPsec"] },
      { id: "ue2", x: 120, y: 308, w: 170, tone: "ue", title: "Phone", lines: ["no P-CSCF in the PCO"] },
      { id: "dns", x: 480, y: 308, tone: "dns", title: "DNS: EasyIMS or core", lines: [fit(dns, 28), "pcscf." + fit(v.domain, 22)] },
      { id: "ims2", x: 840, y: 308, tone: "ims", title: "EasyIMS P-CSCF", lines: [v.pcscf] },
    ],
    links: [
      { a: "ue", b: "smf", label: ["PDN connect / PDU session", "PCO asks for a P-CSCF"], off: -14 },
      { a: "smf", b: "ue", label: "PCO: P-CSCF " + v.pcscf, dashed: true, off: 18 },
      { a: "ue2", b: "dns", label: ["A / NAPTR query for", "pcscf." + fit(v.domain, 22)], off: -14 },
      { a: "dns", b: "ue2", label: "answer " + v.pcscf, dashed: true, off: 18 },
      { a: "dns", b: "ims2", label: "phone then registers there", off: 0 },
    ],
    notes: [
      { x: 28, y: 176, text: "No DNS is needed on this path. The phone then sends SIP REGISTER to that address, through the UPF." },
      { x: 28, y: 192, text: "The address must be routable from the pool, with no NAT in between (previous requirement)." },
    ],
  };
}

function rxSpec(d: State): Spec {
  const v = vals(d);
  const s = v.s;
  return {
    key: "rx",
    title: "Rx between the P-CSCF and the PCRF",
    desc: `The P-CSCF ${v.pcscf} opens a Diameter connection (Rx) to the PCRF ${s.rx_peer} at ${v.pcrfIp}, port ${s.rx_port}. The PCRF asks the SMF over Gx to set up the dedicated voice bearer, which the SMF installs on the UPF.`,
    h: 250,
    nodes: [
      { id: "ims", x: 110, y: 90, tone: "ims", title: "EasyIMS P-CSCF", lines: [v.pcscf, "pcscf." + fit(v.domain, 22)] },
      { id: "pcrf", x: 480, y: 90, tone: "core", title: "PCRF", lines: [fit(s.rx_peer, 28), v.pcrfIp + ":" + s.rx_port] },
      { id: "smf", x: 850, y: 90, tone: "core", title: "SMF / PGW-C", lines: ["Gx client of the PCRF"] },
      { id: "upf", x: 850, y: 200, w: 150, h: 40, tone: "core", title: "UPF" },
    ],
    links: [
      { a: "ims", b: "pcrf", label: ["Rx (Diameter, TCP/SCTP)", "AAR: voice flow, Framed-IP"], both: true, off: -2 },
      { a: "pcrf", b: "smf", label: ["Gx: RAR", "install QCI 1 rule"], both: true },
      { a: "smf", b: "upf", label: "PFCP", off: 0 },
    ],
    notes: [
      { x: 28, y: 190, text: "Realm " + (s.rx_realm || "<realm>") + ". The PCRF needs a ConnectPeer for the P-CSCF and a ListenOn address EasyIMS reaches." },
      { x: 28, y: 208, text: "The P-CSCF connects from " + v.pcscf + ": routing and firewalls must allow it." },
    ],
  };
}

function n5Spec(d: State): Spec {
  const v = vals(d);
  return {
    key: "n5",
    title: "N5 between the P-CSCF and the PCF, through the SCP",
    desc: `The P-CSCF sends Npcf_PolicyAuthorization requests over HTTP/2 to the SCP at ${v.scp}, which finds the PCF in the NRF. The PCF passes the policy to the SMF over N7.`,
    h: 250,
    nodes: [
      { id: "ims", x: 110, y: 90, tone: "ims", title: "EasyIMS P-CSCF", lines: [v.pcscf, "N5 client (AF)"] },
      { id: "scp", x: 480, y: 90, tone: "core", title: "SCP", lines: [v.scp, "delegated discovery"] },
      { id: "pcf", x: 850, y: 90, tone: "core", title: "PCF", lines: ["found in the NRF", "Npcf_PolicyAuthorization"] },
      { id: "nrf", x: 480, y: 200, w: 150, h: 40, tone: "core", title: "NRF" },
      { id: "smf", x: 850, y: 200, w: 150, h: 40, tone: "core", title: "SMF" },
    ],
    links: [
      { a: "ims", b: "scp", label: ["HTTP/2 (SBI)", "POST app-sessions"], both: true },
      { a: "scp", b: "pcf", label: "forwards to the PCF", both: true },
      { a: "scp", b: "nrf", label: "nnrf-disc: PCF?", off: 0 },
      { a: "pcf", b: "smf", label: "N7: QoS flow", off: 0 },
    ],
    notes: [{ x: 28, y: 236, text: "The SCP must listen on an address EasyIMS can reach (scp.yaml), not only on 127.0.0.x." }],
  };
}

function wifiCoreSpec(d: State): Spec {
  const realm = d.site.epc_realm || "<EPC realm>";
  return {
    key: "wifi_core",
    title: "Wi-Fi calling: the interfaces between the ePDG and the core",
    desc: "The phone builds an IKEv2/IPsec tunnel (SWu) to the ePDG. The ePDG authenticates it with the AAA (SWm), which gets vectors from the core's HSS (SWx). The ePDG opens a GTP session (S2b) to the PGW/SMF, and the AAA authorizes it with the PGW/SMF over S6b.",
    h: 340,
    nodes: [
      { id: "ue", x: 110, y: 80, w: 170, tone: "ue", title: "Phone on Wi-Fi", lines: ["IKEv2, EAP-AKA"] },
      { id: "epdg", x: 400, y: 80, w: 170, tone: "ext", title: "ePDG", lines: ["epdg." + fit(realm, 20)] },
      { id: "aaa", x: 690, y: 80, w: 170, tone: "ext", title: "AAA", lines: ["aaa." + fit(realm, 22)] },
      { id: "hss", x: 690, y: 200, w: 170, tone: "core", title: "HSS", lines: ["SIM keys, SWx"] },
      { id: "smf", x: 400, y: 200, w: 170, tone: "core", title: "SMF / PGW-C", lines: ["ims APN, UE pool"] },
      { id: "upf", x: 400, y: 295, w: 170, h: 44, tone: "core", title: "PGW-U / UPF" },
      { id: "ims", x: 110, y: 295, w: 170, h: 44, tone: "ims", title: "EasyIMS P-CSCF", lines: [] },
    ],
    links: [
      { a: "ue", b: "epdg", label: ["SWu: IKEv2 / IPsec", "UDP 500, 4500"], both: true },
      { a: "epdg", b: "aaa", label: "SWm (Diameter)", both: true },
      { a: "epdg", b: "smf", label: ["S2b: GTPv2-C", "and GTP-U"], both: true },
      { a: "smf", b: "upf", label: "PFCP", off: 0 },
      { a: "upf", b: "ims", label: "IMS pool, no NAT", dashed: true },
      { a: "aaa", b: "hss", label: "SWx: vectors", both: true },
      { a: "aaa", b: "smf", label: "S6b: authorize", both: true },
    ],
    notes: [{ x: 540, y: 310, text: "The ePDG's address must be reachable from" }, { x: 540, y: 324, text: "the Wi-Fi networks (see the DNS row)." }],
  };
}

function wifiApnSpec(d: State): Spec {
  const v = vals(d);
  return {
    key: "wifi_apn",
    title: "Wi-Fi calling: the ePDG's session uses the ims APN and its pool",
    desc: `The ePDG opens its S2b session for the ims APN, so the phone gets an address from the UE IMS pool ${v.poolText} and the SMF hands the ePDG the P-CSCF address ${v.pcscf}. The ePDG passes both to the phone, which registers to the P-CSCF through the tunnel with no NAT on the way.`,
    h: 300,
    nodes: [
      { id: "ue", x: 120, y: 90, w: 180, tone: "ue", title: "Phone", lines: ["address " + fit(v.poolText, 18)] },
      { id: "epdg", x: 480, y: 90, w: 180, tone: "ext", title: "ePDG", lines: ["APN ims", "P-CSCF from the core"] },
      { id: "smf", x: 840, y: 90, w: 180, tone: "core", title: "SMF / PGW", lines: ["ims pool " + fit(v.poolText, 20), "P-CSCF " + v.pcscf] },
      { id: "ims", x: 840, y: 215, w: 180, tone: "ims", title: "EasyIMS P-CSCF", lines: [v.pcscf] },
    ],
    links: [
      { a: "ue", b: "epdg", label: ["IKEv2 config:", "address + P-CSCF"], both: true },
      { a: "epdg", b: "smf", label: ["S2b create session", "APN ims (APCO)"], both: true },
      { a: "smf", b: "ims", label: ["UPF routes the pool", "no NAT"], dashed: true },
    ],
    notes: [
      { x: 28, y: 280, text: "A phone registering from outside the IMS pool is refused by the P-CSCF: an ePDG that picks another APN shows up in the Wi-Fi Calling page's checks." },
    ],
  };
}

function wifiDnsSpec(d: State): Spec {
  const name = d.site.epdg_name || "epdg.epc.<mnc>.<mcc>.pub.3gppnetwork.org";
  return {
    key: "wifi_dns",
    title: "Wi-Fi calling: the Wi-Fi network resolves the ePDG name",
    desc: `A phone on Wi-Fi asks the Wi-Fi network's resolver for ${name}, gets the ePDG's address and opens its IKEv2 tunnel there.`,
    h: 225,
    nodes: [
      { id: "ue", x: 120, y: 90, w: 170, tone: "ue", title: "Phone on Wi-Fi", lines: ["builds the name from its SIM"] },
      { id: "dns", x: 480, y: 90, w: 200, tone: "dns", title: "Wi-Fi network DNS", lines: ["router or resolver", "record to add"] },
      { id: "epdg", x: 840, y: 90, w: 170, tone: "ext", title: "ePDG", lines: ["<ePDG address>", "UDP 500 / 4500"] },
    ],
    links: [
      { a: "ue", b: "dns", label: ["A query for", fit(name, 30)], off: -10 },
      { a: "dns", b: "ue", label: "<ePDG address>", dashed: true, off: 18 },
      { a: "dns", b: "epdg", label: ["the record's value", "is the ePDG"], dashed: true },
    ],
    notes: [
      { x: 28, y: 165, text: "Then the phone opens its IKEv2 tunnel to that address." },
      { x: 28, y: 185, text: name + "  IN A  <ePDG address phones reach>" },
      { x: 28, y: 205, text: "Android ignores the SIM's ePDG files and always resolves through the network it is on." },
    ],
  };
}

function chargingSpec(key: "chf" | "ocs" | "gy", d: State): Spec {
  const v = vals(d);
  const ims = { id: "ims", x: 130, y: 90, tone: "ims" as Tone, title: "EasyIMS charging", lines: [v.pcscf] } as N;
  if (key === "gy") {
    return {
      key,
      title: "Gy: the SMF's data charging leaves the ims APN alone",
      desc: "The SMF charges data sessions to the OCS over Diameter Gy, but must not do so for the ims APN, which EasyIMS charges itself.",
      h: 200,
      nodes: [
        { id: "smf", x: 190, y: 90, tone: "core", title: "SMF / PGW-C", lines: ["internet APN: Gy on", "ims APN: Gy off"] },
        { id: "ocs", x: 770, y: 90, tone: "ext", title: "OCS", lines: ["data credit control"] },
      ],
      links: [{ a: "smf", b: "ocs", label: ["Diameter Gy", "internet APN only"], both: true }],
    };
  }
  return {
    key,
    title: key === "chf" ? "Online charging over Nchf to the CHF" : "Online charging over Diameter Ro to the OCS",
    desc: "EasyIMS's charging gateway reserves and reports credit for each call with the charging system of the core.",
    h: 200,
    nodes: [
      ims,
      key === "chf"
        ? { id: "cs", x: 830, y: 90, tone: "ext", title: "CHF", lines: ["Nchf_ConvergedCharging v3", "HTTP/2"] }
        : { id: "cs", x: 830, y: 90, tone: "ext", title: "OCS", lines: ["Diameter Ro", "peer allowed by identity"] },
    ],
    links: [{ a: "ims", b: "cs", label: key === "chf" ? ["Nchf over HTTP/2", "create / update / release"] : ["Diameter Ro (CCR / CCA)", "initial, update, terminate"], both: true }],
    notes: [{ x: 28, y: 175, text: "The charging system must be reachable from EasyIMS, and must accept EasyIMS as a client." }],
  };
}

function mmsSpec(d: State): Spec {
  const v = vals(d);
  return {
    key: "mms_route",
    title: "MMS: the MMS pool reaches MM1 without address translation",
    desc: "A phone's MMS data session gets an address from the MMS pool; its traffic must reach EasyIMS's MM1 listener without source NAT.",
    h: 200,
    nodes: [
      { id: "ue", x: 120, y: 90, w: 170, tone: "ue", title: "Phone", lines: ["MMS APN, own pool"] },
      { id: "upf", x: 480, y: 90, tone: "core", title: "UPF / PGW-U", lines: ["route to MM1", "no SNAT toward MM1"] },
      { id: "mm1", x: 840, y: 90, w: 170, tone: "ims", title: "EasyIMS MM1", lines: ["near " + v.media] },
    ],
    links: [
      { a: "ue", b: "upf", label: "GTP-U", both: true },
      { a: "upf", b: "mm1", label: ["HTTP, MMS pool", "source address kept"], both: true },
    ],
  };
}

/** specFor picks the diagram a core requirement gets, by its key. A
 * requirement that isn't about the network has none. */
export function specFor(key: string | undefined, d: State): Spec | undefined {
  switch (key) {
    case "routing":
      return routingSpec(d);
    case "pcscf":
      return pcscfSpec(d);
    case "rx":
      return rxSpec(d);
    case "n5":
      return n5Spec(d);
    case "wifi_core":
      return wifiCoreSpec(d);
    case "wifi_apn":
    case "wifi_epdg":
      return wifiApnSpec(d);
    case "wifi_dns":
      return wifiDnsSpec(d);
    case "chf":
    case "ocs":
    case "gy":
      return chargingSpec(key, d);
    case "mms_route":
      return mmsSpec(d);
    default:
      return undefined;
  }
}

/** RequirementDiagram draws what a networking requirement means on the
 * network, or nothing for a requirement that is not about it. */
export function RequirementDiagram({
  k,
  d,
}: {
  k: string | undefined;
  d: State;
}): ReactNode {
  const spec = specFor(k, d);
  if (!spec) return null;
  if (k === "routing")
    return (
      <>
        <Diagram spec={spec} />
        <CoreNeighborsList r={d.ue_routing} />
      </>
    );
  return <Diagram spec={spec} />;
}
