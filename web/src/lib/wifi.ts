// Wi-Fi calling (VoWiFi, ADR-0028) helpers for the GUI. The checks mirror
// internal/ims/wifi.go (WiFi.validate) so the IMS setup card can flag a bad
// value before the server's preview does.

/** epdgName is the ePDG name phones build from the home PLMN (TS 23.003
 * 19.4.2.9), as Site.EPDGName on the server: the MNC padded to 3 digits. */
export function epdgName(mcc: string, mnc: string): string {
  if (!/^\d{3}$/.test(mcc) || !/^\d{2,3}$/.test(mnc)) return "";
  const m = mnc.length === 2 ? "0" + mnc : mnc;
  return `epdg.epc.mnc${m}.mcc${mcc}.pub.3gppnetwork.org`;
}

/** The server's fqdnRe (internal/ims/site.go), applied to a lowercased name. */
const fqdnRe =
  /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$/;

type IP = { v: 4 | 6; bytes: number[] };

function parseIPv4(s: string): number[] | null {
  const parts = s.split(".");
  if (parts.length !== 4) return null;
  const out: number[] = [];
  for (const p of parts) {
    // Go's netip refuses leading zeros ("010") and empty octets.
    if (!/^(0|[1-9]\d{0,2})$/.test(p)) return null;
    const n = Number(p);
    if (n > 255) return null;
    out.push(n);
  }
  return out;
}

function parseIPv6(s: string): number[] | null {
  if (!s.includes(":") || s.includes("%")) return null;
  let head = s;
  let tail4: number[] = [];
  // A trailing dotted IPv4 part (::ffff:192.0.2.1).
  const lastColon = s.lastIndexOf(":");
  if (s.slice(lastColon + 1).includes(".")) {
    const v4 = parseIPv4(s.slice(lastColon + 1));
    if (!v4) return null;
    tail4 = v4;
    head = s.slice(0, lastColon + 1) + "0:0";
  }
  const halves = head.split("::");
  if (halves.length > 2) return null;
  const group = (x: string) => (x === "" ? [] : x.split(":"));
  const left = group(halves[0]);
  const right = halves.length === 2 ? group(halves[1]) : [];
  const groups = left.length + right.length;
  if (halves.length === 1 ? groups !== 8 : groups > 7) return null;
  const all = [
    ...left,
    ...Array<string>(halves.length === 2 ? 8 - groups : 0).fill("0"),
    ...right,
  ];
  const bytes: number[] = [];
  for (const g of all) {
    if (!/^[0-9a-fA-F]{1,4}$/.test(g)) return null;
    const n = parseInt(g, 16);
    bytes.push(n >> 8, n & 0xff);
  }
  if (tail4.length) bytes.splice(12, 4, ...tail4);
  return bytes;
}

/** parseIP reads an IPv4 or IPv6 address the way Go's netip.ParseAddr
 * does (zones aside); null when it isn't one. */
export function parseIP(s: string): IP | null {
  const v4 = parseIPv4(s);
  if (v4) return { v: 4, bytes: v4 };
  const v6 = parseIPv6(s);
  return v6 ? { v: 6, bytes: v6 } : null;
}

/** unmap turns an IPv4-mapped IPv6 address (::ffff:a.b.c.d) into IPv4. */
function unmap(ip: IP): IP {
  if (
    ip.v === 6 &&
    ip.bytes.slice(0, 10).every((b) => b === 0) &&
    ip.bytes[10] === 0xff &&
    ip.bytes[11] === 0xff
  ) {
    return { v: 4, bytes: ip.bytes.slice(12) };
  }
  return ip;
}

const isUnspecified = (ip: IP) => ip.bytes.every((b) => b === 0);
function isLoopback(ip: IP) {
  const u = unmap(ip);
  return u.v === 4
    ? u.bytes[0] === 127
    : u.bytes.slice(0, 15).every((b) => b === 0) && u.bytes[15] === 1;
}
function isMulticast(ip: IP) {
  const u = unmap(ip);
  return u.v === 4 ? u.bytes[0] >= 224 && u.bytes[0] <= 239 : u.bytes[0] === 0xff;
}

/** epdgAddressError checks the ePDG check's address: blank (the PLMN
 * name), a unicast IP address, or a host name. */
export function epdgAddressError(value: string): string | undefined {
  const a = value.trim().toLowerCase();
  if (!a) return undefined;
  const ip = parseIP(a);
  if (ip) {
    if (isUnspecified(ip) || isLoopback(ip) || isMulticast(ip)) {
      return "Use the ePDG's real address: not 0.0.0.0, a loopback or a multicast address.";
    }
    return undefined;
  }
  if (!fqdnRe.test(a)) {
    return "Enter an IP address or a full host name such as epdg.example.net.";
  }
  return undefined;
}

/** resolverError checks the ePDG check's DNS server: blank (this host's
 * resolver) or an IP address. */
export function resolverError(value: string): string | undefined {
  const r = value.trim();
  if (!r) return undefined;
  const ip = parseIP(r);
  if (!ip || isUnspecified(ip) || isMulticast(ip)) {
    return "Enter the DNS server's IP address, such as 192.168.1.1.";
  }
  return undefined;
}

/** identityUser is what GET /ims/ue-access matches an identity on: the
 * user part of an IMPU or IMPI (sip:001010000009901@ims… → 001010000009901,
 * tel:+15550009901 → 15550009901), without a leading "+". */
export function identityUser(id: string): string {
  let u = id.trim();
  const colon = u.indexOf(":");
  if (/^(sips?|tel):/i.test(u) && colon >= 0) u = u.slice(colon + 1);
  const end = u.search(/[@;]/);
  if (end >= 0) u = u.slice(0, end);
  return u.replace(/^\+/, "");
}

/** identityKeys turns a subscriber's identities (IMSI, MSISDNs, IMPUs,
 * IMPI) into the distinct, sorted values to ask /ims/ue-access for. */
export function identityKeys(ids: (string | null | undefined)[]): string[] {
  const out = new Set<string>();
  for (const id of ids) {
    if (!id) continue;
    const u = identityUser(id);
    if (u) out.add(u);
  }
  return [...out].sort();
}

/** cellAccessLabel names the access in a Cellular-Network-Info header
 * (3GPP-E-UTRAN-FDD, 3GPP-NR-TDD, …) in plain words. */
export function cellAccessLabel(access?: string): string {
  const a = (access ?? "").toUpperCase();
  if (!a) return "";
  if (a.startsWith("3GPP-NR")) return "5G NR";
  if (a.startsWith("3GPP-E-UTRAN")) return "LTE";
  if (a.startsWith("3GPP-UTRAN")) return "3G";
  if (a.startsWith("3GPP-GERAN")) return "2G";
  return access ?? "";
}

/** ageText says how long ago, in seconds, as "45 s", "3 min" or "2 h 5 min". */
export function ageText(seconds: number): string {
  if (seconds < 60) return `${seconds} s`;
  const m = Math.floor(seconds / 60);
  if (m < 60) return `${m} min`;
  const h = Math.floor(m / 60);
  if (h < 48) return m % 60 ? `${h} h ${m % 60} min` : `${h} h`;
  return `${Math.floor(h / 24)} days`;
}
