import * as React from "react";
import type { Schemas } from "@/lib/api";
import { cn } from "@/lib/utils";
import {
  Callout,
  Card,
  CardHeader,
  Empty,
  ErrorBox,
  Select,
  Spinner,
  Switch,
} from "@/components/ui";
import { messageLook, levels } from "@/lib/explain/colors";
import { tokenizeLogs, type LogLine } from "@/lib/explain/tokenize";
import type { Roles } from "@/lib/explain/roles";
import { fmtTime } from "@/routes/trace";
import { Explainable, TokenRow } from "./Explain";
import { hopEx } from "./explainers";

type Analysis = Schemas["TraceAnalysis"];

const levelFilters = {
  all: () => true,
  info: (l: LogLine) => l.level !== "debug",
  warn: (l: LogLine) => l.level === "warn" || l.level === "error",
} as const;

export function PathAndLogs({
  analysis,
  loading,
  error,
  roles,
  callids,
}: {
  analysis?: Analysis;
  loading: boolean;
  error: unknown;
  roles: Roles;
  callids: string[];
}) {
  const [onlyMatching, setOnlyMatching] = React.useState(false);
  const [lv, setLv] = React.useState<keyof typeof levelFilters>("all");
  const lines = React.useMemo(() => {
    if (!analysis) return [];
    const ctx = { who: roles.describe, callids, fmtTime };
    return tokenizeLogs(analysis.logs, ctx);
  }, [analysis, roles, callids]);
  if (loading)
    return (
      <div className="grid place-items-center py-10">
        <Spinner />
      </div>
    );
  if (!analysis) return <ErrorBox error={error} />;
  const shown = lines.filter(
    (l) => (!onlyMatching || l.match) && levelFilters[lv](l),
  );
  const counts = { error: 0, warn: 0 };
  for (const l of lines)
    if (l.level === "error" || l.level === "warn") counts[l.level]++;
  return (
    <div className="flex flex-col gap-3">
      <Card className="overflow-hidden">
        <CardHeader
          title="Path"
          description={
            analysis.failed_at
              ? `Stopped at ${analysis.failed_at}`
              : "The initial request, its final responses and the Diameter around it. Click a hop for what it means."
          }
        />
        <ol className="px-2 py-1.5 text-[13px]">
          {analysis.path.map((h, i) => {
            const look = messageLook({
              proto: h.proto,
              method: h.label.split(" ")[0],
              is_request: h.status === 0,
              status: h.status,
            });
            return (
              <li key={i}>
                <Explainable
                  ex={() => hopEx(h)}
                  className={cn(
                    "flex w-full gap-3 px-2 py-0.5 hover:no-underline",
                    look.severity === "error" && "bg-err-soft/50",
                  )}
                >
                  <span className="mono w-24 shrink-0 text-[12px] text-fg-subtle">
                    {fmtTime(h.ts)}
                  </span>
                  <span
                    className={cn(
                      "mono w-10 shrink-0 text-[10px] leading-5 font-bold",
                      look.text,
                    )}
                    title={look.label}
                  >
                    {look.tag}
                  </span>
                  <span className="w-64 shrink-0 truncate text-fg-muted">
                    {h.from} → {h.to}
                  </span>
                  <span className={cn(look.weight, look.text)}>{h.label}</span>
                </Explainable>
              </li>
            );
          })}
        </ol>
      </Card>
      <Card className="overflow-hidden">
        <CardHeader
          title="Logs"
          description={
            <>
              {analysis.units
                .map((u) => u.replace(".service", ""))
                .join(", ") || "no units"}{" "}
              · {fmtTime(analysis.from)} – {fmtTime(analysis.until)} ·{" "}
              <span className={levels.error.text}>{counts.error} errors</span>,{" "}
              <span className={levels.warn.text}>{counts.warn} warnings</span>.
              Click a line or any part of it for an explanation.
            </>
          }
          actions={
            <>
              <Select
                value={lv}
                onChange={(e) =>
                  setLv(e.target.value as keyof typeof levelFilters)
                }
                aria-label="Log levels"
              >
                <option value="all">All levels</option>
                <option value="info">Hide DEBUG</option>
                <option value="warn">Warnings and errors</option>
              </Select>
              <Switch
                checked={onlyMatching}
                onCheckedChange={setOnlyMatching}
                label="Only lines about this dialog"
              />
            </>
          }
        />
        {analysis.logs_error && (
          <Callout tone="warn" className="mx-3 my-2">
            {analysis.logs_error}
          </Callout>
        )}
        {shown.length === 0 ? (
          <Empty title="No log lines in this window" />
        ) : (
          <div className="mono max-h-[70vh] overflow-auto bg-bg py-1.5 text-[12px] leading-[19px]">
            {shown.map((l, i) => (
              <TokenRow
                key={i}
                line={l}
                className={cn(
                  // Wrapped text hangs under the message, past time and node.
                  "border-l-2 border-transparent pr-3 pl-[calc(23ch+0.75rem)] -indent-[23ch] break-all whitespace-pre-wrap hover:bg-surface-2",
                  l.match && "border-accent bg-accent-soft/50",
                )}
              />
            ))}
          </div>
        )}
      </Card>
    </div>
  );
}
