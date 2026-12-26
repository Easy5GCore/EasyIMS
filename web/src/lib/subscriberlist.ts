// What the Subscribers list derives from the HSS rows, the P-CSCF's UE
// access and the voicemail boxes: the stat cards, the filters and the access
// of each subscriber. No React here: `node --test` runs the tests.
import { identityUser } from "./wifi.ts";
import { ACCESSES, type Access } from "./access.ts";

export interface SubRow {
  imsi: string;
  msisdn: string;
  extra_msisdns: readonly string[];
  iccid?: string;
  enabled: boolean;
  registered: boolean;
}

export interface UeRow {
  impu: string;
  access: Access;
}

export interface Filters {
  q: string;
  reg: "" | "registered" | "unregistered";
  access: "" | Access;
  status: "" | "enabled" | "disabled";
}

export const noFilters: Filters = { q: "", reg: "", access: "", status: "" };

export const isFiltered = (f: Filters) => !!(f.q || f.reg || f.access || f.status);

/** accessBySub maps each subscriber's IMSI to the accesses its phones
 * registered over: a UE is matched by the user part of its IMPU against the
 * IMSI and every MSISDN. */
export function accessBySub(
  subs: readonly SubRow[],
  ues: readonly UeRow[],
): Map<string, Access[]> {
  const owner = new Map<string, string>();
  for (const s of subs) {
    for (const id of [s.imsi, s.msisdn, ...s.extra_msisdns]) {
      const u = identityUser(id ?? "");
      if (u) owner.set(u, s.imsi);
    }
  }
  const out = new Map<string, Set<Access>>();
  for (const u of ues) {
    const imsi = owner.get(identityUser(u.impu));
    if (!imsi) continue;
    (out.get(imsi) ?? out.set(imsi, new Set()).get(imsi)!).add(u.access);
  }
  const res = new Map<string, Access[]>();
  for (const [imsi, set] of out) res.set(imsi, ACCESSES.filter((a) => set.has(a)));
  return res;
}

/** filterSubs applies the search and the three filters. A subscriber is
 * registered by the HSS's S-CSCF assignment; the access filter looks at the
 * accesses its phones registered over. */
export function filterSubs<T extends SubRow>(
  subs: readonly T[],
  f: Filters,
  access: ReadonlyMap<string, readonly Access[]>,
): T[] {
  const q = f.q.trim().toLowerCase();
  return subs.filter((s) => {
    if (q) {
      const hay = [s.imsi, s.msisdn, ...s.extra_msisdns, s.iccid ?? ""];
      if (!hay.some((h) => h.toLowerCase().includes(q))) return false;
    }
    if (f.reg === "registered" && !s.registered) return false;
    if (f.reg === "unregistered" && s.registered) return false;
    if (f.status === "enabled" && !s.enabled) return false;
    if (f.status === "disabled" && s.enabled) return false;
    if (f.access && !(access.get(s.imsi) ?? []).includes(f.access)) return false;
    return true;
  });
}

export interface Stats {
  total: number;
  registered: number;
  notRegistered: number;
  disabled: number;
  /** Phones registered per access (a subscriber on two accesses counts in both). */
  byAccess: Record<Access, number>;
  /** Subscribers with voicemail on; null when no mailbox exists at all. */
  voicemail: number | null;
}

export function subStats(
  subs: readonly SubRow[],
  access: ReadonlyMap<string, readonly Access[]>,
  mailboxes: readonly { imsi: string; enabled: boolean }[],
): Stats {
  const byAccess: Record<Access, number> = { lte: 0, nr: 0, wifi: 0 };
  for (const s of subs) for (const a of access.get(s.imsi) ?? []) byAccess[a]++;
  const registered = subs.filter((s) => s.registered).length;
  const have = new Set(subs.map((s) => s.imsi));
  const vm = mailboxes.filter((b) => b.enabled && have.has(b.imsi)).length;
  return {
    total: subs.length,
    registered,
    notRegistered: subs.length - registered,
    disabled: subs.filter((s) => !s.enabled).length,
    byAccess,
    voicemail: mailboxes.length ? vm : null,
  };
}
