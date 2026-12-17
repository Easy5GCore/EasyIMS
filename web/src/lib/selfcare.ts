// Self-recovery and host changes on the Health page (ADR-0043;
// internal/agent/watchdog.go, internal/agent/hostguard.go).

export type WatchState =
  | "ok"
  | "settling"
  | "problem"
  | "gave_up"
  | "held"
  | "off"
  | "not_in_use"
  | "recovering";

export interface WatchCfg {
  enabled: boolean;
  off: string[];
}

/** watchLabel is the word shown for a component's state. */
export function watchLabel(s: WatchState): string {
  switch (s) {
    case "ok":
      return "healthy";
    case "settling":
      return "starting";
    case "problem":
      return "fault seen";
    case "gave_up":
      return "gave up";
    case "held":
      return "stopped on purpose";
    case "off":
      return "recovery off";
    case "not_in_use":
      return "not in use";
    case "recovering":
      return "recovering";
  }
}

export type WatchTone = "ok" | "warn" | "err" | "neutral" | "info";

export function watchTone(s: WatchState): WatchTone {
  switch (s) {
    case "ok":
      return "ok";
    case "gave_up":
      return "err";
    case "problem":
    case "recovering":
      return "warn";
    case "settling":
      return "info";
    default:
      return "neutral";
  }
}

/** unitName drops ".service" from a unit name. */
export function unitName(u: string): string {
  return u.replace(/\.service$/, "");
}

/** setUnitRecovery returns cfg with recovery turned on or off for a unit. */
export function setUnitRecovery(
  cfg: WatchCfg,
  unit: string,
  on: boolean,
): WatchCfg {
  const off = cfg.off.filter((u) => u !== unit);
  if (!on) off.push(unit);
  off.sort();
  return { ...cfg, off };
}

/** sameCfg tells whether two settings are the same. */
export function sameCfg(a: WatchCfg, b: WatchCfg): boolean {
  if (a.enabled !== b.enabled || a.off.length !== b.off.length) return false;
  const x = [...a.off].sort();
  const y = [...b.off].sort();
  return x.every((u, i) => u === y[i]);
}

/** Components worth a line above the table: not healthy and not off. */
export function needsAttention(
  cs: { state: WatchState }[],
): number {
  return cs.filter((c) => c.state === "gave_up" || c.state === "problem")
    .length;
}
