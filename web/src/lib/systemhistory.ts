// The System page's History: its changes as the audit log records them
// (the hostname, the OS settings, the GUI's certificate, backups). These
// settings have no versioned store, so the history reads the audit log and
// has no rollback.
import type { AuditEntry, AuditGroup } from "./audithistory.ts";

export const systemHistoryGroups: AuditGroup[] = [
  { key: "host", label: "Host", actions: ["host.settings", "host.time"] },
  {
    key: "os",
    label: "Operating system",
    actions: ["os.swap", "os.sysctl", "os.access", "os.storage.", "os.updates.", "os.job.", "os.shutdown", "os.reboot"],
  },
  { key: "tls", label: "Certificate", actions: ["tls."] },
  { key: "backup", label: "Backup & restore", actions: ["backup."] },
];

type Obj = Record<string, unknown>;
const obj = (v: unknown): Obj => (v && typeof v === "object" && !Array.isArray(v) ? (v as Obj) : {});
const str = (v: unknown): string => (typeof v === "string" ? v : typeof v === "number" ? String(v) : "");
const list = (v: unknown): string[] => (Array.isArray(v) ? v.map(str).filter(Boolean) : []);

/** describeSystemChange words an audit record: what was done, and to what. */
export function describeSystemChange(r: AuditEntry): { what: string; detail: string } {
  const d = obj(r.details);
  switch (r.action) {
    case "host.settings":
      return {
        what: "Changed the hostname",
        detail: [str(d.hostname) && `to ${str(d.hostname)}`, str(d.timezone) && `timezone ${str(d.timezone)}`]
          .filter(Boolean)
          .join(" · "),
      };
    case "host.time":
      return { what: "Changed the time settings", detail: list(d.servers).join(", ") };
    case "os.swap":
      return { what: "Set the swap file", detail: Number(d.size_mb) ? `${str(d.size_mb)} MiB` : "off" };
    case "os.sysctl":
      return { what: "Set kernel parameters", detail: list(d.keys).join(", ") };
    case "os.access":
      return {
        what: "Set the SSH access",
        detail: [
          d.enabled === false ? "SSH off" : `listens on ${str(d.listen)}`,
          d.password_auth === true ? "passwords allowed" : "keys only",
          `${str(d.break_glass_keys) || "0"} break-glass keys`,
        ].join(" · "),
      };
    case "os.storage.grow":
      return { what: "Grew the root file system", detail: "" };
    case "os.updates.apply":
      return { what: "Installed OS updates", detail: str(d.scope) };
    case "os.updates.policy":
      return {
        what: "Set the update policy",
        detail: d.security_auto === false ? "security updates not automatic" : "security updates automatic",
      };
    case "os.job.confirm":
      return { what: "Kept a change that waited for its confirm", detail: r.target_id ?? "" };
    case "os.job.revert":
      return { what: "Reverted a change that waited for its confirm", detail: r.target_id ?? "" };
    case "os.shutdown":
      return { what: "Shut the host down", detail: str(d.reason) };
    case "os.reboot":
      return { what: "Rebooted the host", detail: str(d.reason) };
    case "tls.issue":
      return {
        what: "Issued a certificate from the appliance CA",
        detail: [...list(d.dns_names), ...list(d.ips)].join(", "),
      };
    case "tls.upload":
      return { what: "Installed an uploaded certificate", detail: str(d.subject) };
    default:
      return { what: r.action, detail: str(r.target_id) };
  }
}
