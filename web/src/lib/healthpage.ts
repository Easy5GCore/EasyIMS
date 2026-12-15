// Pure helpers of the Health page: the card groups, the explanations of the
// figures the daemons report, and the summary figures of the top row.
import type { Schemas } from "@/lib/api";

export type NF = Schemas["NFHealth"];
export type UnitBrief = Schemas["UnitBrief"];

export const GROUPS = [
  {
    key: "signalling",
    title: "Signalling",
    note: "The CSCFs: SIP signalling for registration and calls.",
  },
  {
    key: "subscriber",
    title: "Subscriber data",
    note: "The HSS and the subscriber database behind it.",
  },
  { key: "media", title: "Media", note: "Voice and video relay." },
  {
    key: "services",
    title: "Services",
    note: "Application servers: MMTel, PSTN breakout, SMS, MMS, charging.",
  },
  {
    key: "platform",
    title: "Platform",
    note: "DNS, monitoring, clock, backups and EasyIMS itself.",
  },
] as const;

export type GroupKey = (typeof GROUPS)[number]["key"];
export type Group = (typeof GROUPS)[number];

/** groupOf is the group a function's card belongs to. */
export function groupOf(f: Pick<NF, "group">): Group | undefined {
  return GROUPS.find((g) => g.key === f.group);
}

/** byGroup orders the functions as the page's one grid of cards shows
 * them: group by group in the order of GROUPS, each group in the order the
 * API lists it. A function of a group this page doesn't know comes last. */
export function byGroup<T extends Pick<NF, "group">>(fns: T[]): T[] {
  const rank = (f: T) => {
    const i = GROUPS.findIndex((g) => g.key === f.group);
    return i < 0 ? GROUPS.length : i;
  };
  return fns
    .map((f, i) => ({ f, i }))
    .sort((a, b) => rank(a.f) - rank(b.f) || a.i - b.i)
    .map(({ f }) => f);
}

export type GroupStat = Group & {
  count: number;
  /** Functions of the group that aren't Healthy. */
  bad: number;
  /** The worst status in the group, as a tone: err when one is Down, warn
   * when one Needs attention, neutral when one is Not running. */
  tone: "ok" | "warn" | "err" | "neutral";
  /** The group's first card, to scroll to. */
  first: NF;
};

/** groupStats is each group that has a card, in page order, with how many
 * of its functions are healthy. */
export function groupStats(fns: NF[]): GroupStat[] {
  const out: GroupStat[] = [];
  for (const g of GROUPS) {
    const of = fns.filter((f) => f.group === g.key);
    if (of.length === 0) continue;
    const has = (s: NF["status"]) => of.some((f) => f.status === s);
    out.push({
      ...g,
      count: of.length,
      bad: of.filter((f) => f.status !== "ok").length,
      tone: has("down")
        ? "err"
        : has("warn")
          ? "warn"
          : has("off")
            ? "neutral"
            : "ok",
      first: of[0],
    });
  }
  return out;
}

/** anchorOf is the element id of a function's card. */
export function anchorOf(f: Pick<NF, "key">) {
  return `fn-${f.key}`;
}

/** What each figure counts, by the label the daemon's status gives it. */
const metricTips: Record<string, string> = {
  "Registered contacts":
    "Phone contacts (one per device and access) in registered state in the P-CSCF's table.",
  "Registered IMPUs":
    "Public identities (IMPUs, the numbers and SIP addresses of the phones) registered at the P-CSCF.",
  "Contacts not registered":
    "Contact records kept after a failed keepalive or a de-registration until they expire; not counted as registered.",
  Contacts: "Contact records in the table, one per registered device.",
  "IMPU records": "Public identities the S-CSCF holds records for.",
  "IMPUs kept unregistered":
    "Identities the S-CSCF keeps without registration (for example for terminating calls to a phone that isn't registered).",
  "Registrations accepted":
    "REGISTER requests answered with success since the daemon started.",
  "Registrations rejected":
    "REGISTER requests refused since the daemon started.",
  Dialogs: "Calls and other SIP dialogs the function is tracking right now.",
  "Active calls": "Calls in progress through this function right now.",
  "Active transactions":
    "SIP transactions (a request and its answers) in flight right now.",
  "UAR timeouts":
    "User-Authorization-Requests to the HSS that got no answer in time (I-CSCF to HSS, Cx).",
  "LIR timeouts":
    "Location-Information-Requests to the HSS that got no answer in time (I-CSCF to HSS, Cx).",
  "MAR/SAR timeouts":
    "Multimedia-Auth and Server-Assignment requests to the HSS that got no answer in time (S-CSCF to HSS, Cx).",
  "Rx sessions":
    "Rx (policy) sessions the P-CSCF holds open with the PCRF, one per call that reserves a voice bearer.",
  "Rx AAR failures":
    "Rx authorization requests the PCRF refused or didn't answer: a call that could not get its voice bearer.",
  "Rx signalling lost":
    "Rx sessions the PCRF ended or lost while a call was up.",
  "N5 authorization failures":
    "N5 (5G policy) authorization requests the policy function refused.",
  "N5 signalling lost": "N5 sessions that ended or were lost during a call.",
  "Active sessions": "Media sessions the relay has open right now.",
  "Packets/s": "Media packets relayed per second, over all sessions.",
  "Errors/s": "Media packets per second the relay could not forward.",
  "Sessions handled": "Media sessions relayed since the daemon started.",
  "Media timeouts":
    "Sessions closed because no media arrived for too long since the daemon started.",
  "Shared memory":
    "How much of the daemon's shared memory is in use. A full pool makes it drop requests.",
  "IMS-registered subscribers":
    "Subscribers the HSS lists as registered in the IMS.",
  "Names resolving": "IMS names whose DNS answer is the expected one.",
  Waiting: "SMS waiting for delivery.",
  Delivered: "Messages delivered since the daemon started.",
  "Failed or expired": "Messages that failed or ran out of time.",
  "Registered for SMS": "Phones registered for SMS over IMS.",
  Calls: "Calls through the gateway right now.",
  Channels: "Asterisk channels open right now.",
  "Carriers up": "PSTN carriers (trunks) that answer their OPTIONS pings.",
  "Subscribers with services":
    "Subscribers with supplementary-service settings (call forwarding, barring and so on).",
  "Phones registered for Ut":
    "Phones the Ut interface knows about, so a phone can edit its services.",
  "Call decisions":
    "Calls the service logic made a decision for since it started.",
  "Decision errors": "Call decisions that failed since it started.",
  "Waiting to be fetched": "MMS waiting for the phone to download them.",
  "Expired or rejected": "MMS that expired, were rejected or can't be reached.",
  "Sent by phones": "MMS the MMSC accepted from phones.",
  Refused: "MMS the MMSC refused.",
  "Targets up": "Prometheus scrape targets answering.",
  Retention: "How long Prometheus keeps its data.",
  Grafana: "The Grafana version running.",
  "Clock synchronised": "Whether chrony has locked the host clock to a source.",
  Offset:
    "How far the host clock is from its reference right now (positive: fast).",
  Stratum:
    "Distance to a reference clock: 1 is attached to one, each hop adds one.",
  "Time sources": "NTP sources chrony is configured with.",
  "CHFs answering": "Charging functions that answered the gateway.",
  "Gateway sessions": "Charging sessions the gateway holds open.",
};

/** metricTip explains a figure of a function card. */
export function metricTip(label: string, fn: string): string {
  if (metricTips[label]) return metricTips[label];
  if (label.startsWith("Crashes"))
    return "Crashes of this function's services recorded by systemd-coredump over the last 7 days.";
  if (label.endsWith("charging peers up"))
    return "Diameter peers of that function toward the charging system (Ro) that are connected.";
  if (label.includes(": last good"))
    return "When the last backup of that kind finished successfully.";
  if (label.includes(": next run")) return "When the schedule runs next.";
  return `${label}, as ${fn} reports it through its own status interface.`;
}

/** unitUptime is the seconds a unit has been active, or undefined. */
export function unitUptime(u: UnitBrief, now: number): number | undefined {
  if (u.active !== "active" || !u.since) return undefined;
  const t = Date.parse(u.since);
  if (!Number.isFinite(t) || t <= 0) return undefined;
  return Math.max(0, (now - t) / 1000);
}

/** cpuText formats CPU seconds used. */
export function cpuText(sec?: number): string {
  if (!sec || sec <= 0) return "";
  if (sec < 60) return `${sec.toFixed(1)} s`;
  if (sec < 3600) return `${(sec / 60).toFixed(1)} min`;
  return `${(sec / 3600).toFixed(1)} h`;
}

export type SocketGroup = { proto: string; addr: string; ports: string };

type Sock = { proto: string; addr: string; port: number };

/** groupSockets folds sockets of one protocol and address into port lists
 * with ranges ("5060, 5100-5109"), so a P-CSCF with one socket per phone
 * stays readable. TCP first, then UDP; the wildcard addresses are "*". */
export function groupSockets(socks: Sock[]): SocketGroup[] {
  const by = new Map<string, number[]>();
  for (const s of socks) {
    const addr = s.addr === "0.0.0.0" || s.addr === "::" ? "*" : s.addr;
    const k = `${s.proto}\u0000${addr}`;
    const ports = by.get(k) ?? [];
    if (!ports.includes(s.port)) ports.push(s.port);
    by.set(k, ports);
  }
  const out: SocketGroup[] = [];
  for (const [k, ports] of by) {
    const [proto, addr] = k.split("\u0000");
    ports.sort((a, b) => a - b);
    const parts: string[] = [];
    for (let i = 0; i < ports.length;) {
      let j = i;
      while (j + 1 < ports.length && ports[j + 1] === ports[j] + 1) j++;
      parts.push(
        j > i + 1
          ? `${ports[i]}-${ports[j]}`
          : ports.slice(i, j + 1).join(", "),
      );
      i = j + 1;
    }
    out.push({ proto, addr, ports: parts.join(", ") });
  }
  return out.sort(
    (a, b) => a.proto.localeCompare(b.proto) || a.addr.localeCompare(b.addr),
  );
}

export type LogGroup<T> = { line: T; count: number };

/** groupLogs folds lines that differ only in their numbers (ports, sizes,
 * ids) into the newest one with a count. The input is newest first. */
export function groupLogs<T extends { message: string; unit: string }>(
  lines: T[],
): LogGroup<T>[] {
  const out: LogGroup<T>[] = [];
  const idx = new Map<string, number>();
  for (const l of lines) {
    const k = `${l.unit}\u0000${l.message.replace(/\d+/g, "#")}`;
    const i = idx.get(k);
    if (i === undefined) {
      idx.set(k, out.length);
      out.push({ line: l, count: 1 });
    } else out[i].count++;
  }
  return out;
}

export type Summary = {
  total: number;
  healthy: number;
  problems: { fn: NF; text: string }[];
  restarts: number;
  restartedUnits: number;
  crashes24h: number;
  oldest?: { unit: string; seconds: number };
  youngest?: { unit: string; seconds: number };
  /** The functions that aren't healthy, by status. */
  down: number;
  warn: number;
};

/** summarize computes the figures of the top row from the functions. */
export function summarize(fns: NF[], now: number): Summary {
  const s: Summary = {
    total: fns.length,
    healthy: 0,
    problems: [],
    restarts: 0,
    restartedUnits: 0,
    crashes24h: 0,
    down: 0,
    warn: 0,
  };
  const seen = new Set<string>();
  for (const f of fns) {
    if (f.status === "ok") s.healthy++;
    if (f.status === "down") s.down++;
    if (f.status === "warn") s.warn++;
    for (const p of f.problems) s.problems.push({ fn: f, text: p });
    for (const c of f.crashes?.items ?? []) {
      if (now - Date.parse(c.at) < 86_400_000) s.crashes24h++;
    }
    for (const u of f.units) {
      if (seen.has(u.name)) continue;
      seen.add(u.name);
      s.restarts += u.restarts;
      if (u.restarts > 0) s.restartedUnits++;
      const up = unitUptime(u, now);
      if (up === undefined) continue;
      if (!s.oldest || up > s.oldest.seconds)
        s.oldest = { unit: u.name, seconds: up };
      if (!s.youngest || up < s.youngest.seconds)
        s.youngest = { unit: u.name, seconds: up };
    }
  }
  return s;
}
