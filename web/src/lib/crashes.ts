// A function's crashes on the Health page, and what acknowledging them
// covers (internal/ims/crashack.go, internal/ims/health.go addCrashes).

export interface CrashLike {
  unit: string;
  at: string;
  signal?: string;
  cause?: "fault" | "signal" | "self";
  sender_pid?: number;
  sender_user?: string;
  acknowledged: boolean;
}

/** crashCause says why a process crashed, from its core file's siginfo. */
export function crashCause(c: CrashLike): string {
  switch (c.cause) {
    case "fault":
      return "a fault in the process (the kernel raised the signal)";
    case "self":
      return "raised by the process itself (abort or an assertion)";
    case "signal": {
      const who = c.sender_user ? `, user ${c.sender_user}` : "";
      return `sent by another process (PID ${c.sender_pid ?? "?"}${who}), not a fault`;
    }
  }
  return "cause not known (the core file was not kept)";
}

/** toAcknowledge lists the crashes an acknowledgement covers now. */
export function toAcknowledge<T extends CrashLike>(items: T[]): T[] {
  return items.filter((c) => !c.acknowledged);
}

/** ackNoteMax matches the API's limit on the note. */
export const ackNoteMax = 500;
