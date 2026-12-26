// Pure helpers of System > Operating system: the kernel parameter list, the
// allowed-source list, the confirm window's countdown and the job's words.
// Pure, so they are tested without a browser (npm --prefix web test).

/** parseSysctl reads "key = value" lines (comments with # are skipped) into a map; the first bad line is the error. */
export function parseSysctl(text: string): { values: Record<string, string>; error?: string } {
  const values: Record<string, string> = {};
  const lines = text.split("\n");
  for (let i = 0; i < lines.length; i++) {
    const l = lines[i].trim();
    if (!l || l.startsWith("#")) continue;
    const m = /^([a-z0-9_]+(?:\.[A-Za-z0-9_-]+)+)\s*=\s*(.+)$/.exec(l);
    if (!m) return { values, error: `Line ${i + 1}: write key = value, for example vm.swappiness = 10.` };
    values[m[1]] = m[2].trim();
  }
  return { values };
}

/** formatSysctl is the inverse: sorted "key = value" lines. */
export function formatSysctl(values: Record<string, string> | undefined): string {
  return Object.keys(values ?? {})
    .sort()
    .map((k) => `${k} = ${(values ?? {})[k]}`)
    .join("\n");
}

/** parseSources reads one network (CIDR) per line or comma; the first bad entry is the error. */
export function parseSources(text: string): { list: string[]; error?: string } {
  const list = text
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean);
  for (const s of list) {
    if (!/^[0-9a-fA-F:.]+\/\d{1,3}$/.test(s)) return { list, error: `${s} is not a network in CIDR form, for example 192.0.2.0/24.` };
  }
  return { list };
}

/** One break-glass key line of the form: "user key [expires]". */
export interface KeyRow {
  user: string;
  key: string;
  expires?: string;
}

/** keyProblem says what is wrong with a key row, or "" when it is fine. */
export function keyProblem(r: KeyRow): string {
  if (!/^[a-z_][a-z0-9_-]{0,31}$/.test(r.user) || r.user === "root") return "Give an existing local user other than root.";
  const f = r.key.trim().split(/\s+/);
  if (f.length < 2 || !/^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com)$/.test(f[0]))
    return "Paste a public key line: ssh-ed25519 AAAA... comment.";
  if (r.expires && Number.isNaN(Date.parse(r.expires))) return "The expiry is not a date.";
  return "";
}

/** secondsLeft counts down to a confirm deadline (never below 0). */
export function secondsLeft(deadline: string | undefined, now: number): number {
  if (!deadline) return 0;
  const t = Date.parse(deadline);
  return Number.isNaN(t) ? 0 : Math.max(0, Math.ceil((t - now) / 1000));
}

/** jobWords words a job's state for a one-line status. */
export function jobWords(j: { state: string; step?: string; error?: string; kind: string }): string {
  switch (j.state) {
    case "queued":
      return "Waiting to start";
    case "running":
      return j.step ? `Running: ${j.step}` : "Running";
    case "awaiting_confirm":
      return "Applied, waiting for you to confirm";
    case "succeeded":
      return "Done";
    case "reverted":
      return "Not confirmed in time: the old settings are back";
    case "canceled":
      return "Canceled";
    case "failed":
      return j.error ? `Failed: ${j.error}` : "Failed";
    default:
      return j.state;
  }
}

/** jobDone is true when the job reached a final state. */
export function jobDone(state: string): boolean {
  return ["succeeded", "failed", "reverted", "canceled"].includes(state);
}

/** fmtMB shows MiB as "2 GiB" or "512 MiB". */
export function fmtMB(mb: number): string {
  return mb >= 1024 && mb % 1024 === 0 ? `${mb / 1024} GiB` : `${mb} MiB`;
}

/** powerBody builds the reboot or shutdown request for this node's role. */
export function powerBody(role: { paired?: boolean; role?: string } | undefined, switchFirst: boolean, reason: string) {
  const active = !!role?.paired && role.role !== "standby";
  return {
    acknowledge: true as const,
    reason: reason.trim() || undefined,
    ...(active ? (switchFirst ? { switch_first: true } : { force: true }) : {}),
  };
}
