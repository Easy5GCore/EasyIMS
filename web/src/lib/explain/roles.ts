// Who is who in a trace: maps addresses to the roles of the flow's
// participants (UE1, P-CSCF, I-CSCF, S-CSCF, HSS, PCF/SCP) and describes
// a hop in plain words.

export interface Participant {
  key: string;
  label: string;
  role: string;
  addrs: string[];
  /** MO: originated the call or SMS; MT: was reached by it. */
  direction?: string;
  /** Who a UE is: from the dialog's SIP, resolved against the HSS. */
  subscriber?: SubscriberRef | null;
  /** A UE's access ("lte", "nr", "wifi"), from P-Access-Network-Info. */
  access?: string[] | null;
  /** "dialog": said in this dialog; "earlier": what the UE said before. */
  access_from?: string;
}

export interface SubscriberRef {
  imsi?: string;
  msisdn?: string;
  impu?: string;
  known: boolean;
}

/** The parts of the IMS site settings the descriptions use. */
export interface SiteInfo {
  pcscf?: {
    ip: string;
    port: number;
    ipsec: boolean;
    ipsec_client_port: number;
    ipsec_server_port: number;
    ipsec_max_conn: number;
    /** Address towards the packet core (Rx, N5); blank: the SIP address. */
    core_ip?: string;
  };
  icscf?: { ip: string; port: number };
  scscf?: { ip: string; port: number };
  hss?: { ip: string; diameter_port: number };
  n5?: { enabled: boolean; scp_ip: string; pcf_ip: string; scp_port: number };
  rx?: { enabled: boolean; peer_ip: string; port: number };
}

/** Defaults of internal/ims/site.go, used until the site settings load. */
export const defaultSite: SiteInfo = {
  pcscf: {
    ip: "",
    port: 5060,
    ipsec: true,
    ipsec_client_port: 5100,
    ipsec_server_port: 6100,
    ipsec_max_conn: 10,
  },
  icscf: { ip: "127.0.1.1", port: 4060 },
  scscf: { ip: "127.0.1.2", port: 6060 },
  hss: { ip: "127.0.1.3", diameter_port: 3868 },
};

/** Splits "ip:port", "[v6]:port", "ip" and "proto:ip:port". */
export function splitAddr(a: string): { ip: string; port?: number } {
  let s = a.trim().replace(/^(udp|tcp|tls|sctp|ws|wss):/i, "");
  const v6 = /^\[([^\]]+)\](?::(\d+))?$/.exec(s);
  if (v6) return { ip: v6[1], port: v6[2] ? Number(v6[2]) : undefined };
  const m = /^([^:]+):(\d+)$/.exec(s);
  if (m) return { ip: m[1], port: Number(m[2]) };
  s = s.replace(/[;>,)].*$/, "");
  return { ip: s };
}

export interface Who {
  /** "UE1", "P-CSCF", "HSS", or the address itself. */
  name: string;
  role: string;
  /** "UE1 (10.62.0.244)", "P-CSCF (IPsec server port 6101)". */
  text: string;
  /** IPsec protected P-CSCF port. */
  protectedPort?: "client" | "server";
}

export class Roles {
  private byAddr = new Map<string, number>();
  private byIp = new Map<string, Set<number>>();
  private names: string[] = [];
  readonly parts: Participant[];
  readonly site: SiteInfo;

  constructor(parts: Participant[], site: SiteInfo = defaultSite) {
    this.parts = parts;
    this.site = site;
    let ue = 0;
    parts.forEach((p, i) => {
      this.names[i] = p.role === "UE" ? `UE${++ue}` : p.label;
      for (const a of p.addrs) {
        this.byAddr.set(a, i);
        const { ip } = splitAddr(a);
        const s = this.byIp.get(ip) ?? new Set<number>();
        s.add(i);
        this.byIp.set(ip, s);
      }
      // "UE 10.62.0.244" names its address even with no port seen.
      const ueIp = /^UE (\S+)$/.exec(p.key)?.[1];
      if (ueIp) {
        const s = this.byIp.get(ueIp) ?? new Set<number>();
        s.add(i);
        this.byIp.set(ueIp, s);
      }
    });
  }

  /** Short column name: "UE1", "P-CSCF". */
  nameOf(i: number) {
    return this.names[i] ?? this.parts[i]?.label ?? "?";
  }

  /** Column label for the ladder header: "UE1", "PSTN GW". */
  columnLabel(i: number) {
    const p = this.parts[i];
    if (!p) return "?";
    return p.role === "UE" ? this.names[i] : p.label;
  }

  /**
   * The PCF column that carries the SCP's address: the P-CSCF's N5
   * requests go to the SCP, and a PCF NATed behind the SCP's host
   * notifies from there.
   */
  private viaScp(i: number) {
    const p = this.parts[i];
    const n5 = this.site.n5;
    return (
      p?.role === "PCF" &&
      !!n5?.enabled &&
      !!n5.scp_ip &&
      p.addrs.some((a) => splitAddr(a).ip === n5.scp_ip)
    );
  }

  /**
   * The header's second line: a UE's number (else IMSI, else address);
   * "via the SCP" under a PCF reached through the SCP.
   */
  columnSub(i: number) {
    const p = this.parts[i];
    if (this.viaScp(i)) return "via the SCP";
    if (!p || p.role !== "UE") return "";
    const s = p.subscriber;
    if (s?.msisdn) return `+${s.msisdn}`;
    if (s?.imsi) return s.imsi;
    return p.key.slice(3);
  }

  /** "UE1 +15550009901 (10.62.0.244)" style text naming a UE fully. */
  ueText(i: number) {
    const p = this.parts[i];
    if (!p || p.role !== "UE") return this.nameOf(i);
    const sub = this.columnSub(i);
    const ip = p.key.slice(3);
    return sub && sub !== ip
      ? `${this.names[i]} ${sub} (${ip})`
      : `${this.names[i]} (${ip})`;
  }

  private portNote(
    role: string,
    port?: number,
  ): Pick<Who, "protectedPort"> & {
    note?: string;
  } {
    const pc = this.site.pcscf;
    if (role !== "P-CSCF" || !pc || port === undefined) return {};
    const n = pc.ipsec_max_conn || 10;
    if (
      pc.ipsec &&
      port >= pc.ipsec_client_port &&
      port < pc.ipsec_client_port + n
    )
      return {
        protectedPort: "client",
        note: `IPsec client port ${port}`,
      };
    if (
      pc.ipsec &&
      port >= pc.ipsec_server_port &&
      port < pc.ipsec_server_port + n
    )
      return {
        protectedPort: "server",
        note: `IPsec server port ${port}`,
      };
    if (port === pc.port) return { note: `unprotected port ${port}` };
    return { note: `port ${port}` };
  }

  /**
   * Describes an address by its role; undefined when unknown. N5 (HTTP/2)
   * rows get no port note: their P-CSCF end is its N5 listener (traces
   * recorded before that used its SIP address, only to place the arrow),
   * where the SIP port notes say nothing useful.
   */
  who(addr: string, proto?: string): Who | undefined {
    const { ip, port } = splitAddr(addr);
    if (!ip) return undefined;
    let i = port !== undefined ? this.byAddr.get(`${ip}:${port}`) : undefined;
    if (i === undefined) {
      const s = this.byIp.get(ip);
      if (s && s.size === 1) i = [...s][0];
      else if (s && s.size > 1 && port === undefined) {
        const names = [...s].map((k) => this.nameOf(k));
        return {
          name: names.join("/"),
          role: "",
          text: `${ip} (${names.join(", ")})`,
        };
      }
    }
    if (i === undefined) return this.siteWho(ip, proto === "n5" ? undefined : port);
    const p = this.parts[i];
    const name = this.nameOf(i);
    if (p.role === "UE") return { name, role: "UE", text: `${name} (${ip})` };
    if (this.viaScp(i)) return { name, role: p.role, text: `${name} (via the SCP)` };
    const pn = this.portNote(p.role, proto === "n5" ? undefined : port);
    return {
      name,
      role: p.role,
      text: pn.note ? `${name} (${pn.note})` : name,
      protectedPort: pn.protectedPort,
    };
  }

  /** Falls back on the site settings for addresses not in the flow. */
  private siteWho(ip: string, port?: number): Who | undefined {
    const s = this.site;
    const at = (role: string, name = role): Who => {
      const pn = this.portNote(role, port);
      return {
        name,
        role,
        text: pn.note ? `${name} (${pn.note})` : name,
        protectedPort: pn.protectedPort,
      };
    };
    if (
      s.pcscf?.ip === ip &&
      (port === undefined ||
        port === s.pcscf.port ||
        this.portNote("P-CSCF", port).protectedPort)
    )
      return at("P-CSCF");
    if (s.icscf?.ip === ip && (port === undefined || port === s.icscf.port))
      return at("I-CSCF");
    if (s.scscf?.ip === ip && (port === undefined || port === s.scscf.port))
      return at("S-CSCF");
    if (s.hss?.ip === ip) return at("HSS");
    // The SCP's address is the PCF's column: the P-CSCF's N5 requests go
    // there, and a PCF behind the SCP's host (NATed) notifies from it.
    if (s.n5?.enabled && s.n5.scp_ip === ip)
      return at("PCF", "PCF (via the SCP)");
    if (s.n5?.enabled && s.n5.pcf_ip && s.n5.pcf_ip === ip) return at("PCF");
    if (s.rx?.enabled && s.rx.peer_ip === ip) return at("PCRF");
    // The P-CSCF's core-facing address: its Rx and N5 end.
    if (s.pcscf?.core_ip && s.pcscf.core_ip === ip) return at("P-CSCF");
    if (s.pcscf?.ip === ip)
      return { name: ip, role: "", text: `${ip}:${port} (the IMS host)` };
    return undefined;
  }

  /** Text for templates: the role description, or undefined. */
  describe = (addr: string): string | undefined => this.who(addr)?.text;
}

/** One sentence about a hop between two columns of the flow. */
export function hopPhrase(
  r: Roles,
  m: {
    src: string;
    dst: string;
    transport: string;
    proto: string;
    method: string;
    is_request: boolean;
    status: number;
  },
): string {
  const a = r.who(m.src, m.proto);
  const b = r.who(m.dst, m.proto);
  const from = a?.text ?? m.src;
  const to = b?.text ?? m.dst;
  const t = m.transport ? ` over ${m.transport.toUpperCase()}` : "";
  return `From ${from} to ${to}${t}.`;
}

/** What this hop means in an IMS flow, from the roles at both ends. */
export function legPhrase(
  srcRole: string,
  dstRole: string,
  method: string,
  isRequest: boolean,
): string | undefined {
  const reg = method === "REGISTER";
  const k = `${srcRole}>${dstRole}`;
  if (isRequest) {
    switch (k) {
      case "UE>P-CSCF":
        return reg
          ? "The UE registers through its P-CSCF, the first IMS hop it talks to."
          : "The UE sends the request to its P-CSCF, the entry point of the originating side.";
      case "P-CSCF>I-CSCF":
        return "The P-CSCF forwards the REGISTER to the I-CSCF of the home network, which asks the HSS (UAR) which S-CSCF serves the user.";
      case "P-CSCF>S-CSCF":
        return "The P-CSCF forwards the originating request to the S-CSCF learnt from the Service-Route at registration.";
      case "I-CSCF>S-CSCF":
        return reg
          ? "The I-CSCF hands the REGISTER to the S-CSCF chosen from the HSS answer (UAA)."
          : "The I-CSCF routes the terminating request to the callee's S-CSCF found with a Location-Info-Request (LIR) to the HSS.";
      case "S-CSCF>I-CSCF":
        return "The originating S-CSCF hands the request to the I-CSCF, which finds the callee's S-CSCF (LIR to the HSS).";
      case "S-CSCF>P-CSCF":
        return "The terminating S-CSCF sends the request to the callee's P-CSCF using the Path stored at registration.";
      case "P-CSCF>UE":
        return "The P-CSCF delivers the request to the UE over its registered (IPsec protected) flow.";
      case "S-CSCF>S-CSCF":
        return "The S-CSCF passes the request from its originating to its terminating handling (both users are served by the same S-CSCF).";
      case "S-CSCF>AS/TAS":
        return reg
          ? "The S-CSCF sends a copy of the registration to the application server (third-party REGISTER, iFC). The MMTel TAS learns where the phone registered from, for Ut."
          : "The S-CSCF sends the request to an application server because an initial filter criterion (iFC) matched; for the MMTel TAS, to apply the served user's supplementary services.";
      case "AS/TAS>S-CSCF":
        return "The application server returns the request to the S-CSCF after its services ran. A new Request-URI with a History-Info entry means the call was forwarded.";
    }
    return undefined;
  }
  switch (k) {
    case "P-CSCF>UE":
      return "The P-CSCF relays the response back to the UE that sent the request.";
    case "UE>P-CSCF":
      return "The callee UE answers its P-CSCF.";
    case "S-CSCF>P-CSCF":
      return "The S-CSCF answers the P-CSCF.";
    case "I-CSCF>P-CSCF":
      return "The I-CSCF answers the P-CSCF.";
    case "S-CSCF>I-CSCF":
      return "The S-CSCF answers the I-CSCF, which passes the answer back.";
    case "I-CSCF>S-CSCF":
      return "The I-CSCF passes the answer back toward the originating S-CSCF.";
    case "P-CSCF>S-CSCF":
      return "The callee's P-CSCF passes the UE's answer back to the S-CSCF.";
  }
  return undefined;
}
