import { useQuery } from "@tanstack/react-query";
import { CheckCircle2, XCircle } from "lucide-react";
import { type Schemas } from "@/lib/api";
import { api, unwrap } from "@/lib/api";
import { fmtRelative } from "@/lib/utils";
import {
  ACTION_WORDS,
  changeWords,
  checksSummary,
  checkWords,
  MODE_WORDS,
  modeLabel,
  phaseWords,
  stepWords,
} from "@/lib/easydns";
import { Badge, Callout, Card, CardHeader, Spinner } from "@/components/ui";
import { JobSteps, useJob } from "@/components/config/JobProgress";
import { KV } from "./shared";

type Preview = Schemas["HandoverPreview"];

export function useHandover() {
  return useQuery({
    queryKey: ["dns-handover"],
    queryFn: () => unwrap(api.GET("/dns/handover")),
    refetchInterval: (q) => (q.state.data?.busy ? 2000 : 20_000),
  });
}

/** JobCard follows the deployment job a handover or revert runs as. */
export function JobCard({ jobId }: { jobId?: number }) {
  const { data: job } = useJob(jobId);
  if (!jobId) return null;
  if (!job) return <Spinner />;
  const withWords = job.steps.filter((s) => stepWords(s.name));
  return (
    <Card>
      <CardHeader title={job.title} description="Every step is part of one deployment: a failed check rolls the earlier steps back in reverse order." />
      <div className="p-3">
        <JobSteps job={job} />
      </div>
      {withWords.length > 0 && (
        <ul className="space-y-1 border-t border-line px-4 py-3 text-xs text-fg-muted">
          {withWords.map((s) => (
            <li key={s.name}>
              <span className="font-medium text-fg">{s.name}:</span>{" "}
              {stepWords(s.name)}
            </li>
          ))}
        </ul>
      )}
    </Card>
  );
}

export function HandoverTab({ jobId }: { jobId?: number }) {
  const q = useHandover();
  if (q.isLoading) return <Spinner />;
  const p = q.data as Preview | undefined;
  if (!p) return null;
  const last = p.last;
  const ph = phaseWords(last.phase);
  const sum = checksSummary(p.checks);
  const showJob = jobId ?? (last.job_id ? last.job_id : undefined);
  return (
    <div className="space-y-4">
      <Card>
        <CardHeader
          title="DNS Handover"
          description="Move EasyIMS's zones to EasyDNS: the core owns the EasyDNS pair and publishes them there; EasyIMS's BIND stays on this host as a forward-only cache that asks ns1 and ns2."
          actions={<Badge tone={p.mode === "easydns" ? "ok" : "neutral"}>{modeLabel(p.mode)}</Badge>}
        />
        <dl className="grid gap-x-8 gap-y-1.5 p-4 sm:grid-cols-2">
          <KV label="EasyIMS DNS Mode">{modeLabel(p.mode)}</KV>
          <KV label="Core Linked">
            <Badge tone={p.linked ? "ok" : "err"}>{p.linked ? "Yes" : "No"}</Badge>
          </KV>
          {p.servers.length > 0 && (
            <KV label="EasyDNS Name Servers" mono>
              {p.servers.join(", ")}
            </KV>
          )}
          <KV label="Last Run">
            <Badge tone={ph.tone}>{ph.label}</Badge>{" "}
            {last.action && (
              <span className="text-fg-muted">{ACTION_WORDS[last.action]}</span>
            )}
          </KV>
          {last.finished_at && (
            <KV label="Finished">{fmtRelative(last.finished_at)}</KV>
          )}
        </dl>
        <p className="border-t border-line px-4 py-3 text-[12.5px] text-fg-muted">
          {MODE_WORDS[p.mode]?.text} {ph.text}
          {last.error && <> {last.error}</>}
        </p>
        {last.rollback && (
          <div className="border-t border-line px-4 py-3">
            <Callout
              tone={last.rollback.ok ? "info" : "err"}
              title={last.rollback.ok ? "Rolled Back, Previous DNS Answers" : "Rolled Back, Previous DNS Does Not Answer"}
            >
              <span className="text-[13px]">{last.rollback.detail}</span>
            </Callout>
          </div>
        )}
      </Card>

      {p.mode === "local" && (
        <Card>
          <CardHeader
            title="Checks"
            description="All of these must hold before the switch, and the job runs them again as its first step."
            actions={<Badge tone={sum.tone}>{sum.text}</Badge>}
          />
          {p.checks.length === 0 ? (
            <p className="p-4 text-[13px] text-fg-muted">Nothing checked yet.</p>
          ) : (
            <ul className="divide-y divide-line">
              {p.checks.map((c, i) => {
                const w = checkWords(c.id);
                return (
                  <li key={`${c.id}-${c.server ?? ""}-${i}`} className="flex gap-3 px-4 py-2.5">
                    {c.ok ? (
                      <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-ok" />
                    ) : (
                      <XCircle className="mt-0.5 size-4 shrink-0 text-err" />
                    )}
                    <div className="min-w-0 text-[13px]">
                      <p className="font-medium text-fg">
                        {w.title}
                        {c.server && (
                          <span className="mono ml-2 text-xs text-fg-muted">{c.server}</span>
                        )}
                      </p>
                      <p className="text-fg-muted">{c.detail}</p>
                      <p className="text-xs text-fg-subtle">{w.means}</p>
                      {!c.ok && w.fix && (
                        <p className="text-xs text-err">How to fix: {w.fix}</p>
                      )}
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </Card>
      )}

      {p.changes.length > 0 && (
        <Card>
          <CardHeader
            title={p.mode === "easydns" ? "Taking It Back" : "What The Handover Does"}
            description="In this order, as one deployment. A failed check afterwards undoes it in reverse."
          />
          <ol className="list-decimal space-y-2 py-3 pr-4 pl-9 text-[13px]">
            {p.changes.map((c) => (
              <li key={c.id}>
                <p className="text-fg">{c.text}</p>
                <p className="text-xs text-fg-subtle">{changeWords(c.id)}</p>
              </li>
            ))}
          </ol>
        </Card>
      )}
      <JobCard jobId={showJob} />
    </div>
  );
}
