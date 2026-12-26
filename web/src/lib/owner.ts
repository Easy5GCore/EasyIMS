// Ownership by EasyManager (GET /owner): the words and logic the shell's
// banner, the read-only pages and the Owner page share. Pure, so
// owner.test.ts can check them.
import type { Schemas } from "./api";

export type OwnerStatus = Schemas["OwnerStatus"];
export type OwnerRecord = Schemas["OwnerRecord"];
export type OwnerCodeInfo = Schemas["OwnerCodeInfo"];
export type OwnerNewCode = Schemas["OwnerNewCode"];
export type CodeState = OwnerCodeInfo["state"];

export const CODE_STATE_LABELS: Record<CodeState, { label: string; tone: "info" | "warn" | "err" | "ok"; help: string }> = {
  waiting: { label: "Waiting", tone: "info", help: "The code is open: paste it into EasyManager. It works once, for an hour." },
  contacted: { label: "Contacted", tone: "info", help: "EasyManager proved the code and may claim the node now." },
  expired: { label: "Expired", tone: "warn", help: "The code is older than an hour and no longer works. Make a new one." },
  burnt: { label: "Burnt", tone: "err", help: "Five wrong attempts burnt the code. Make a new one." },
  used: { label: "Used", tone: "ok", help: "EasyManager claimed the node with this code; it works no more." },
};

/** The pages whose forms are all configuration the owner alone changes: while
 * EasyManager owns the node and the person is not signed in through it, their
 * controls are off. Pages that also hold tools (SMS and MMS test sends, call
 * records, alerts, HA maintenance, the system page's reboot) only show the
 * banner: their owned writes answer 409 managed_by_easymanager. */
export const READ_ONLY_PAGES = ["/ims", "/packet-core", "/charging", "/pstn", "/mmtel", "/wifi", "/network", "/dns", "/config", "/secrets"];

/** Pages that show the "Managed by EasyManager" banner. */
export const BANNER_PAGES = [...READ_ONLY_PAGES, "/system", "/ha", "/sms", "/mms", "/alerts", "/calls", "/logs", "/services"];

const under = (path: string, p: string) => path === p || path.startsWith(p + "/");

/** isReadOnlyPage: the page's forms are off while owned. */
export function isReadOnlyPage(path: string): boolean {
  return READ_ONLY_PAGES.some((p) => under(path, p));
}

/** showsBanner: the page shows the banner while owned. */
export function showsBanner(path: string): boolean {
  return BANNER_PAGES.some((p) => under(path, p));
}

/** managedBy words the badge ("" when no EasyManager owns the node). */
export function managedBy(st: OwnerStatus | undefined): string {
  return st?.owned && st.owner ? `Managed by EasyManager: ${st.owner.name}` : "";
}

/** managerUrl is where EasyManager's web UI is: the record's url, else its first node. */
export function managerUrl(rec: Pick<OwnerRecord, "url" | "nodes"> | undefined): string {
  return rec?.url || rec?.nodes?.[0]?.url || "";
}

/** locked: the person can't change owned settings here (the node is owned and they did not come through EasyManager). */
export function locked(st: OwnerStatus | undefined, viaOwner: boolean | undefined): boolean {
  return !!st?.owned && !viaOwner;
}

/** codeTimeLeft words the time left on a code ("" once it no longer works). */
export function codeTimeLeft(c: Pick<OwnerCodeInfo, "state" | "expires_at">, now: number): string {
  if (c.state !== "waiting" && c.state !== "contacted") return "";
  const s = Math.floor((Date.parse(c.expires_at) - now) / 1000);
  if (s <= 0) return "Expired";
  const m = Math.floor(s / 60);
  return m > 0 ? `${m} min left` : `${s} s left`;
}
