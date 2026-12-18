// Helpers of the IMS setup wizard's Addressing card. The addresses
// themselves are planned by the API (POST /ims/addressing/plan); this is
// only what the form needs to offer its choices and spot typos before a
// round trip.

export interface HostAddr {
  interface: string;
  address: string;
  prefix: number;
  family: "ipv4" | "ipv6";
  up: boolean;
}

const v4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/;

function toInt(a: string): number | null {
  const m = v4.exec(a);
  if (!m) return null;
  const o = m.slice(1).map(Number);
  if (o.some((n) => n > 255)) return null;
  return ((o[0] << 24) >>> 0) + (o[1] << 16) + (o[2] << 8) + o[3];
}

const fromInt = (n: number) =>
  [(n >>> 24) & 255, (n >>> 16) & 255, (n >>> 8) & 255, n & 255].join(".");

/** maskSubnet returns the network address and length of an IPv4 CIDR
 * (10.100.0.7/24 gives 10.100.0.0/24), or null when it isn't one. */
export function maskSubnet(cidr: string): string | null {
  const [a, len, extra] = cidr.trim().split("/");
  if (extra !== undefined || len === undefined || !/^\d{1,2}$/.test(len)) return null;
  const bits = Number(len);
  const n = toInt(a);
  if (n === null || bits > 32) return null;
  const mask = bits === 0 ? 0 : (0xffffffff << (32 - bits)) >>> 0;
  return `${fromInt((n & mask) >>> 0)}/${bits}`;
}

/** subnetProblem says why a service subnet can't be used, or "" when it can.
 * Mirrors the server: IPv4, CIDR, not larger than a /16. */
export function subnetProblem(s: string): string {
  const t = s.trim();
  if (t === "") return "Enter the subnet, such as 10.100.0.0/24.";
  const m = maskSubnet(t);
  if (m === null) return "Not an IPv4 subnet. Write it as 10.100.0.0/24.";
  if (Number(m.split("/")[1]) < 16) return "A subnet larger than a /16 is almost certainly a mistake.";
  return "";
}

/** startProblem says why start can't be where a plan begins handing out
 * addresses of subnet (CIDR), or "" when it can. Mirrors the server: a plan
 * never starts at the subnet's first host (.1), its network or broadcast
 * address. Without a usable subnet only the address itself is checked; the
 * gateway is checked by the server, which knows it. */
export function startProblem(start: string, subnet: string): string {
  const t = start.trim();
  if (t === "") return "Enter the address to start from, such as 10.100.0.30. A plan never starts at .1.";
  const a = toInt(t);
  if (a === null) return "Not an IPv4 address.";
  const m = maskSubnet(subnet);
  if (m === null) return "";
  const net = toInt(m.split("/")[0]) as number;
  const bits = Number(m.split("/")[1]);
  const size = 2 ** (32 - bits);
  if (a < net || a >= net + size) return `${t} is outside ${m}.`;
  if (bits >= 31) return "";
  if (a === net) return `${t} is the network address of ${m}.`;
  if (a === net + size - 1) return `${t} is the broadcast address of ${m}.`;
  if (a === net + 1) return `${t} is the first address (.1) of ${m}, normally the router's. Choose a later one.`;
  return "";
}

/** interfaceSubnets lists each interface's IPv4 subnets (masked), for the
 * L2 picker, interfaces in the order they appear. */
export function interfaceSubnets(addrs: HostAddr[]): { interface: string; subnets: string[]; up: boolean }[] {
  const out: { interface: string; subnets: string[]; up: boolean }[] = [];
  for (const a of addrs) {
    if (a.family !== "ipv4") continue;
    const s = maskSubnet(`${a.address}/${a.prefix}`);
    if (!s) continue;
    let e = out.find((x) => x.interface === a.interface);
    if (!e) out.push((e = { interface: a.interface, subnets: [], up: a.up }));
    if (!e.subnets.includes(s)) e.subnets.push(s);
  }
  return out;
}

/** Slot ids the plan fills, as the server names them, for the form's
 * "what is planned" explanation. */
export const plannedSlotHelp = [
  "P-CSCF (SIP from phones)",
  "Media (rtpengine)",
  "Rx and N5 towards the packet core",
  "Ut (XCAP) and MMS (MM1) when on",
  "PSTN media and each SIP trunk when on",
];
