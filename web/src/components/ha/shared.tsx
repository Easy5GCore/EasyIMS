// Shared pieces of the High availability page: its queries and the step
// list of a pairing or an operation (adopt, join, dissolve...).
import { useQuery } from "@tanstack/react-query";
import { CheckCircle2, Circle, CircleX, Loader2 } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import { progressView, stepTone, type ProgressLike } from "@/lib/hapage";
import { Badge } from "@/components/ui";
import { cn } from "@/lib/utils";
import { useLiveQuery } from "@/lib/live";

export type HASettings = Schemas["HASettingsBody"];
export type HAPairing = Schemas["HAPairingBody"];
export type HAEvent = Schemas["HAEvent"];
export type Progress = Schemas["Progress"];

/** The product's words, so EasyIMS can use the same components. */
export const PRODUCT = { name: "EasyIMS", agent: "easyims-agent", what: "the IMS" };

export function useHAStatus(poll = 2_000) {
  return useLiveQuery({ topic: "status:ha-status", queryKey: ["ha-status"], queryFn: () => unwrap(api.GET("/ha/status")), refetchInterval: poll });
}

/** The linked packet core: its nodes and each IMS node's BGP sessions to them (the active node asks its peer). */
export function useHACore(enabled = true, poll = 5_000) {
  return useQuery({ queryKey: ["ha-core"], queryFn: () => unwrap(api.GET("/ha/core")), refetchInterval: poll, enabled });
}

/** This node's file sync state (public on a standby). */
export function useHAFiles(enabled = true, poll = 10_000) {
  return useQuery({
    queryKey: ["ha-files"],
    queryFn: async () => {
      const r = await api.GET("/ha/files");
      return r.response.ok ? (r.data ?? null) : null;
    },
    refetchInterval: poll,
    enabled,
    retry: false,
  });
}

export function useHASettings() {
  return useQuery({ queryKey: ["ha-settings"], queryFn: () => unwrap(api.GET("/ha/settings")), refetchInterval: 10_000 });
}

export function useHAPairing(poll: number | false = 3_000) {
  return useLiveQuery({ topic: "status:ha-pairing", queryKey: ["ha-pairing"], queryFn: () => unwrap(api.GET("/ha/pairing")), refetchInterval: poll });
}

export function useHAEvents(kind: "all" | "role" | "alert" | "action" = "all", days = 14) {
  return useQuery({
    queryKey: ["ha-events", kind, days],
    queryFn: () => unwrap(api.GET("/ha/events", { params: { query: { kind, days, limit: 500 } } })),
    refetchInterval: 15_000,
  });
}

const icon = (state: string) => {
  switch (state) {
    case "done":
      return <CheckCircle2 className="size-4 text-ok" />;
    case "running":
      return <Loader2 className="size-4 animate-spin text-info" />;
    case "failed":
      return <CircleX className="size-4 text-err" />;
    default:
      return <Circle className="size-4 text-fg-subtle" />;
  }
};

/**
 * ProgressSteps lists a command's steps with their state, what each disrupts
 * and its notes (the same lines the CLI prints; never a secret).
 */
export function ProgressSteps({ progress, title, compact }: { progress?: ProgressLike | null; title?: string; compact?: boolean }) {
  if (!progress || progress.steps.length === 0) return null;
  const v = progressView(progress);
  return (
    <div className="min-w-0">
      <div className="mb-2 flex flex-wrap items-center gap-2 text-[13px]">
        {title && <span className="font-medium">{title}</span>}
        <Badge tone={progress.state === "failed" ? "err" : progress.state === "done" ? "ok" : progress.state === "running" ? "info" : "neutral"}>
          {progress.dry_run ? "dry run" : progress.state}
        </Badge>
        {!progress.dry_run && (
          <span className="text-fg-muted">
            {v.done} of {v.total} steps
          </span>
        )}
      </div>
      {!progress.dry_run && progress.state === "running" && (
        <div className="mb-2 h-1.5 overflow-hidden rounded-full bg-surface-2" role="progressbar" aria-valuenow={v.pct} aria-valuemin={0} aria-valuemax={100}>
          <div className="h-full bg-accent transition-all" style={{ width: `${v.pct}%` }} />
        </div>
      )}
      <ol className="space-y-1.5">
        {progress.steps.map((s, i) => (
          <li key={`${i}-${s.name}`} className={cn("flex gap-2 text-[13px]", stepTone(s.state) === "neutral" && !progress.dry_run && "text-fg-muted")}>
            <span className="mt-0.5 shrink-0">{progress.dry_run ? <span className="mono text-[11px] text-fg-subtle">{i + 1}.</span> : icon(s.state)}</span>
            <div className="min-w-0">
              <div>{s.name}</div>
              {s.disrupts && <div className="text-[12px] text-warn">Disrupts: {s.disrupts}</div>}
              {!compact &&
                (s.notes ?? []).map((n, j) => (
                  <div key={j} className="text-[12px] break-words text-fg-muted">
                    {n}
                  </div>
                ))}
            </div>
          </li>
        ))}
      </ol>
      {progress.error && <div className="mt-2 text-[13px] break-words text-err">{progress.error}</div>}
    </div>
  );
}
