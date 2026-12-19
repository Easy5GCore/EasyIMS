// The host reboot flow (System, Host, Operating system updates): when the
// confirmation may be accepted and the state machine behind the "Rebooting
// the host" overlay. Pure, so they are tested without a browser.

import type { OSUpdateStatus } from "./osupdates.ts";

/** The word the operator types before the reboot button works. */
export const REBOOT_WORD = "reboot";

/** Health probe interval and the limits the overlay uses, in milliseconds. */
export const REBOOT_POLL_MS = 3_000;
export const REBOOT_NOT_DOWN_MS = 60_000;
export const REBOOT_GIVE_UP_MS = 600_000;

/** True when the typed confirmation matches (surrounding spaces and case ignored). */
export function rebootConfirmed(typed: string): boolean {
  return typed.trim().toLowerCase() === REBOOT_WORD;
}

/** True when updates left a reboot waiting (the Overview and the card use it). */
export function rebootPending(s: OSUpdateStatus): boolean {
  return s.reboot_required || s.kernel_state === "version-update" || s.kernel_state === "abi-update" || s.microcode_pending;
}

export type RebootPhase = "waiting-down" | "waiting-up" | "back" | "gave-up";

export interface RebootPoll {
  phase: RebootPhase;
  /** Milliseconds since the reboot was accepted. */
  elapsedMs: number;
}

export function startRebootPoll(): RebootPoll {
  return { phase: "waiting-down", elapsedMs: 0 };
}

/**
 * nextRebootPoll applies one health probe: ok is whether /healthz answered.
 * It first waits for a failure (the host went down), then for an answer (the
 * host is back). After REBOOT_GIVE_UP_MS without the second it gives up.
 */
export function nextRebootPoll(s: RebootPoll, ok: boolean, stepMs = REBOOT_POLL_MS): RebootPoll {
  if (s.phase === "back" || s.phase === "gave-up") return s;
  const elapsedMs = s.elapsedMs + stepMs;
  if (s.phase === "waiting-down" && !ok) return { phase: "waiting-up", elapsedMs };
  if (s.phase === "waiting-up" && ok) return { phase: "back", elapsedMs };
  if (elapsedMs >= REBOOT_GIVE_UP_MS) return { phase: "gave-up", elapsedMs };
  return { phase: s.phase, elapsedMs };
}

/** The line the overlay shows under "Rebooting the host…". */
export function rebootPollMessage(s: RebootPoll): string {
  switch (s.phase) {
    case "back":
      return "The host is back";
    case "gave-up":
      return "The host did not come back within 10 minutes. Check the host's console.";
    case "waiting-up":
      return "The host is down. Waiting for it to come back…";
    default:
      return s.elapsedMs >= REBOOT_NOT_DOWN_MS
        ? "The host has not gone down yet"
        : "Waiting for the host to go down…";
  }
}
