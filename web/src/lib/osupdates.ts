// Presentation helpers for the operating-system update status
// (GET /system/os-updates). Pure, so they are tested without a browser.

export type OSKernelState = "unknown" | "current" | "abi-update" | "version-update";

export interface OSUpdateStatus {
  services: string[];
  reboot_required: boolean;
  reboot_packages: string[];
  kernel_state: string;
  kernel_running?: string;
  kernel_expected?: string;
  microcode_pending: boolean;
  needrestart_missing?: boolean;
  error?: string;
  policy_ok: boolean;
  policy_problems: string[];
  units: { unit: string; restartable: boolean }[];
}

/** The sentence the Overview and System pages open with. */
export function osUpdateSummary(s: OSUpdateStatus): string {
  const parts: string[] = [];
  const n = s.services.length;
  if (n > 0) parts.push(`${n} service${n === 1 ? "" : "s"} running on outdated libraries`);
  if (s.reboot_required || s.kernel_state === "version-update" || s.kernel_state === "abi-update") {
    parts.push("a reboot is pending");
  } else if (s.microcode_pending) {
    parts.push("a CPU microcode update waits for a reboot");
  }
  return parts.join(" and ");
}

/** True when the operator has something to do. */
export function osUpdatePending(s: OSUpdateStatus): boolean {
  return osUpdateSummary(s) !== "";
}

/** The warning when the update policy files are missing or were changed. */
export function osPolicyWarning(s: OSUpdateStatus): string {
  if (s.policy_ok) return "";
  return `Automatic restarts are not switched off: ${s.policy_problems.join("; ")}. Run install.sh again to restore the policy.`;
}

/** How many of the listed services the restart action covers. */
export function restartableCount(s: OSUpdateStatus): number {
  return s.units.filter((u) => u.restartable).length;
}

/** Why a reboot is pending, in words. */
export function rebootReason(s: OSUpdateStatus): string {
  const why: string[] = [];
  if (s.kernel_state === "version-update" || s.kernel_state === "abi-update") {
    why.push(`a new kernel is installed (running ${s.kernel_running ?? "?"}, installed ${s.kernel_expected ?? "?"})`);
  }
  if (s.reboot_packages.length > 0) why.push(`updated packages asked for it: ${s.reboot_packages.join(", ")}`);
  if (s.microcode_pending) why.push("a CPU microcode update is waiting");
  return why.join("; ");
}
