// The setup-time acknowledgement that EasyIMS provides no emergency calling
// (ADR-0020, risk R-27). Mirrors internal/ims/emergency.go.

/** EmergencyAck is the API's acknowledgement record (getEmergencyAck). */
export type EmergencyAck = {
  statement: string;
  version: number;
  acknowledged: boolean;
  by?: string;
  by_id?: number;
  at?: string;
  acked_version?: number;
};

/** DeployGate says whether the setup wizard may deploy, and what it must do first. */
export type DeployGate = {
  /** The Deploy button is enabled. */
  canDeploy: boolean;
  /** The acknowledgement must be recorded (POST) before deploying. */
  record: boolean;
  /** Why deploying is blocked, shown next to the Deploy button. */
  reason?: string;
};

/**
 * deployGate decides the wizard's Deploy button from the stored
 * acknowledgement and the checkbox. Until the acknowledgement is loaded,
 * deploying waits; once stored, the checkbox is read-only and ticked.
 */
export function deployGate(
  ack: EmergencyAck | undefined,
  ticked: boolean,
): DeployGate {
  if (!ack) return { canDeploy: false, record: false, reason: "Loading the emergency calling acknowledgement…" };
  if (ack.acknowledged) return { canDeploy: true, record: false };
  if (!ticked)
    return {
      canDeploy: false,
      record: false,
      reason: "Acknowledge that there is no emergency calling first.",
    };
  return { canDeploy: true, record: true };
}

/** fmtAckTime formats when the acknowledgement was given, in UTC so every admin reads the same. */
export function fmtAckTime(at: string): string {
  const d = new Date(at);
  if (isNaN(d.getTime())) return at;
  const date = d.toLocaleDateString("en-GB", {
    day: "numeric",
    month: "short",
    year: "numeric",
    timeZone: "UTC",
  });
  const time = d.toLocaleTimeString("en-GB", {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
    timeZone: "UTC",
  });
  return `${date}, ${time} UTC`;
}

/**
 * ackSummary is one line saying who acknowledged and when, or that nobody
 * has (yet, or since the statement changed).
 */
export function ackSummary(ack: EmergencyAck | undefined): string {
  if (!ack) return "";
  if (ack.by && ack.at) {
    const when = fmtAckTime(ack.at);
    if (ack.acknowledged) return `Acknowledged in IMS setup by ${ack.by} on ${when}.`;
    return `${ack.by} acknowledged an earlier version of this statement on ${when}. IMS setup asks again before it next deploys.`;
  }
  return "Not acknowledged yet: IMS setup asks for it before it deploys.";
}
