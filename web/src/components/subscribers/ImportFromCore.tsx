import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CheckCircle2, MinusCircle, XCircle } from "lucide-react";
import { Link } from "@tanstack/react-router";
import { api, unwrap } from "@/lib/api";
import { useCan } from "@/lib/auth";
import {
  bannerText,
  importBlocked,
  overwriteCandidates,
  overwriteKeeps,
  overwriteReplaces,
  parseResult,
  previewSummary,
  reasonExplain,
  reasonWord,
  resultRows,
  resultSummary,
  rowReason,
  statuses,
  writtenProgress,
  type CoreEntry,
} from "@/lib/coreimport";
import { useCoreLink } from "@/components/packetcore/CoreLinkCard";
import { JobSteps, JobSummary, useJob } from "@/components/config/JobProgress";
import {
  Badge,
  Button,
  Callout,
  Dialog,
  ErrorBox,
  Spinner,
  Switch,
  Table,
  Td,
  Th,
} from "@/components/ui";

/** useCorePreview reads what importing from the linked core would do (no keys are fetched). */
export function useCorePreview(enabled: boolean) {
  return useQuery({
    queryKey: ["core-import-preview"],
    queryFn: () => unwrap(api.GET("/packet-core/link/subscribers/preview")),
    enabled,
    staleTime: 60_000,
    retry: false,
  });
}

/**
 * CoreImportBanner: "EasyOpen5GS has N subscribers not in EasyIMS: Import N".
 * Hidden without a link, without the SIM-keys scope or with nothing new.
 */
export function CoreImportBanner({ onOpen }: { onOpen: () => void }) {
  const can = useCan();
  const { data: link } = useCoreLink();
  const ok = !!link?.linked && link.can_copy_keys && can("subscribers.write");
  const { data: pv } = useCorePreview(ok);
  const text = ok ? bannerText(pv?.counts) : null;
  if (!text || !pv) return null;
  return (
    <div className="mb-3 flex items-center gap-3 rounded-md border border-info/40 bg-info-soft px-3 py-2 text-[13px]">
      <span>{text}</span>
      <Button
        size="sm"
        className="ml-auto"
        onClick={onOpen}
        title="Open the preview of what would be imported. One more click imports the new subscribers; nothing already in EasyIMS is changed."
      >
        Import {pv.counts.new}
      </Button>
    </div>
  );
}

type Phase = "preview" | "overwrite" | "running";

/**
 * ImportFromCore: preview, then import the new subscribers (skipping those
 * already in EasyIMS) or force-overwrite chosen existing ones behind a
 * confirmation; progress and the results summary follow. SIM keys travel from
 * the core to the HSS on the server and are never shown here.
 */
export function ImportFromCore({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const { data: link } = useCoreLink();
  const can = useCan();
  const blocked = link
    ? importBlocked(link, link.import_running)
    : "Reading the link…";
  const preview = useCorePreview(true);
  const pv = preview.data;
  const [phase, setPhase] = useState<Phase>("preview");
  const [imsAccess, setImsAccess] = useState(true);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [jobId, setJobId] = useState<number>();
  const [show, setShow] = useState<"all" | "new" | "existing" | "other">("all");
  const job = useJob(jobId);

  const start = useMutation({
    mutationFn: (body: { imsis?: string[]; overwrite: boolean }) =>
      unwrap(
        api.POST("/packet-core/link/subscribers/import", {
          body: { ...body, ims_access: imsAccess && !!link?.can_give_ims_access },
        }),
      ),
    onSuccess: (r) => {
      setJobId(r.job_id);
      setPhase("running");
    },
  });
  const finish = () => {
    void qc.invalidateQueries({ queryKey: ["subscribers"] });
    void qc.invalidateQueries({ queryKey: ["core-import-preview"] });
    onClose();
  };

  const entries: CoreEntry[] = pv?.entries ?? [];
  const cand = useMemo(() => overwriteCandidates(entries), [entries]);
  const visible = entries.filter((e) =>
    show === "all"
      ? true
      : show === "other"
        ? e.status === "not_eligible" || e.status === "conflict"
        : e.status === show,
  );
  const j = job.data;
  const done = !!j?.finished_at;
  const result = done ? parseResult(j?.result) : null;
  const writeDetail = j?.steps?.find((s) => /write/i.test(s.name))?.detail;
  const pct = writtenProgress(writeDetail);
  const canWrite = can("subscribers.write");

  const footer =
    phase === "running" ? (
      <Button onClick={finish} disabled={!done}>
        Done
      </Button>
    ) : phase === "overwrite" ? (
      <>
        <Button variant="ghost" onClick={() => setPhase("preview")}>
          Back
        </Button>
        <Button
          variant="danger"
          disabled={picked.size === 0 || !canWrite}
          loading={start.isPending}
          onClick={() => start.mutate({ imsis: [...picked], overwrite: true })}
          title="Replace the SIM keys, AMF and phone numbers of the chosen subscribers with the core's. This cannot be undone."
        >
          Force overwrite {picked.size} subscriber{picked.size === 1 ? "" : "s"}
        </Button>
      </>
    ) : (
      <>
        <Button variant="ghost" onClick={onClose}>
          Cancel
        </Button>
        <Button
          variant="outline"
          disabled={!pv || cand.all.length === 0 || !!blocked || !canWrite}
          onClick={() => {
            setPicked(new Set(cand.preselected));
            setPhase("overwrite");
          }}
          title="Choose existing subscribers whose SIM keys and numbers EasyIMS should replace with the core's. Asks for confirmation first."
        >
          Force overwrite {cand.all.length} existing…
        </Button>
        <Button
          disabled={!pv || pv.counts.new === 0 || !!blocked || !canWrite}
          loading={start.isPending}
          onClick={() => start.mutate({ overwrite: false })}
          title="Create every new subscriber with its IMS profile. Subscribers already in EasyIMS are skipped, not changed."
        >
          Import {pv?.counts.new ?? 0} new
        </Button>
      </>
    );

  return (
    <Dialog
      open
      onOpenChange={(v) => !v && (phase === "running" && !done ? undefined : onClose())}
      title="Import subscribers from EasyOpen5GS"
      description="Reads the subscribers of the linked core over its API and creates the IMS profile for each one that has a phone number. SIM keys go from the core to the HSS on the server and are never logged or shown."
      wide
      footer={footer}
    >
      <ErrorBox error={preview.error ?? start.error} className="mb-3" />
      {phase === "running" ? (
        <div className="space-y-3">
          {j && (
            <>
              <JobSummary job={j} />
              {pct !== null && !done && (
                <div
                  className="h-2 overflow-hidden rounded bg-surface-2"
                  title="Subscribers written so far"
                >
                  <div className="h-full bg-accent" style={{ width: `${pct}%` }} />
                </div>
              )}
              <JobSteps job={j} />
            </>
          )}
          {!j && (
            <p className="flex items-center gap-2 text-[13px] text-fg-muted">
              <Spinner /> Starting…
            </p>
          )}
          {done && !result && j?.error && (
            <Callout tone="err" title="The import stopped">
              {j.error}
            </Callout>
          )}
          {result && (
            <>
              <p className="text-[13px] font-medium" title="Created: new subscribers. Overwritten: existing ones replaced by a force overwrite. Skipped: already in EasyIMS or not IMS subscribers. Failed: see the reason.">
                {resultSummary(result)}
              </p>
              {result.core_restart_needed && (
                <Callout tone="info">
                  The core caches subscriber profiles: phones re-attach to get
                  the new ims session (toggle airplane mode), or restart the
                  MME and AMF on EasyOpen5GS.
                </Callout>
              )}
              <div className="max-h-[40vh] overflow-auto rounded-md border border-line">
                <Table>
                  <thead>
                    <tr>
                      <Th>IMSI</Th>
                      <Th>Result</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {resultRows(result).map((r) => (
                      <tr key={r.imsi + r.action}>
                        <Td className="mono">
                          {r.action === "created" || r.action === "overwritten" ? (
                            <Link to="/subscribers/$imsi" params={{ imsi: r.imsi }} className="text-accent underline" title="Open the subscriber">
                              {r.imsi}
                            </Link>
                          ) : (
                            r.imsi
                          )}
                        </Td>
                        <Td>
                          <span className="inline-flex items-center gap-1.5">
                            {r.action === "failed" ? (
                              <XCircle className="size-4 text-err" />
                            ) : r.action === "skipped" ? (
                              <MinusCircle className="size-4 text-warn" />
                            ) : (
                              <CheckCircle2 className="size-4 text-ok" />
                            )}
                            {r.action}
                            {r.reason && (
                              <span className="text-fg-muted" title={reasonExplain(r.reason)}>
                                · {rowReason(r.reason)}
                              </span>
                            )}
                          </span>
                        </Td>
                      </tr>
                    ))}
                  </tbody>
                </Table>
              </div>
            </>
          )}
        </div>
      ) : phase === "overwrite" ? (
        <div className="space-y-3">
          <Callout tone="warn" title="Force overwrite replaces what the core owns">
            <p>For each subscriber you choose, EasyIMS replaces:</p>
            <ul className="mt-1 list-disc pl-5">
              {overwriteReplaces.map((t) => (
                <li key={t}>{t}</li>
              ))}
            </ul>
            <p className="mt-2">and keeps:</p>
            <ul className="mt-1 list-disc pl-5">
              {overwriteKeeps.map((t) => (
                <li key={t}>{t}</li>
              ))}
            </ul>
          </Callout>
          <div className="flex items-center gap-3 text-[13px]">
            <span>
              {picked.size} of {cand.all.length} chosen. Subscribers the core
              changed since the last import are chosen already.
            </span>
            <Button size="sm" variant="ghost" className="ml-auto" onClick={() => setPicked(new Set(cand.all))}>
              Select all
            </Button>
            <Button size="sm" variant="ghost" onClick={() => setPicked(new Set())}>
              Select none
            </Button>
          </div>
          <div className="max-h-[36vh] overflow-auto rounded-md border border-line">
            <Table>
              <thead>
                <tr>
                  <Th className="w-8" />
                  <Th>IMSI</Th>
                  <Th>MSISDN on the core</Th>
                  <Th>Core</Th>
                </tr>
              </thead>
              <tbody>
                {entries
                  .filter((e) => e.status === "existing")
                  .map((e) => (
                    <tr key={e.imsi}>
                      <Td>
                        <input
                          type="checkbox"
                          className="accent-accent"
                          checked={picked.has(e.imsi)}
                          onChange={() =>
                            setPicked((p) => {
                              const n = new Set(p);
                              if (n.has(e.imsi)) n.delete(e.imsi);
                              else n.add(e.imsi);
                              return n;
                            })
                          }
                        />
                      </Td>
                      <Td className="mono">{e.imsi}</Td>
                      <Td className="mono">{e.msisdns.join(", ")}</Td>
                      <Td>
                        {e.changed_on_core ? (
                          <Badge tone="warn" >changed since the import</Badge>
                        ) : (
                          <span className="text-fg-muted">unchanged</span>
                        )}
                      </Td>
                    </tr>
                  ))}
              </tbody>
            </Table>
          </div>
        </div>
      ) : preview.isLoading || !pv ? (
        <p className="flex items-center gap-2 text-[13px] text-fg-muted">
          {preview.isError ? null : (
            <>
              <Spinner /> Reading the core's subscribers…
            </>
          )}
        </p>
      ) : (
        <div className="space-y-3">
          {blocked && (
            <Callout tone="warn" title="The import is not available">
              {blocked}
            </Callout>
          )}
          <p className="text-[13px] font-medium" title="Counts from the core's list; no SIM keys have been fetched.">
            {previewSummary(pv.counts)}
          </p>
          <p className="text-xs text-fg-muted">
            {pv.counts.core} on the core · {pv.counts.only_in_easyims} only in
            EasyIMS (never touched or deleted) · ims data network:{" "}
            <span className="mono">{pv.ims_dnn}</span>
            {pv.counts.changed_on_core > 0 &&
              ` · ${pv.counts.changed_on_core} changed on the core since the import`}
          </p>
          {link?.can_give_ims_access && pv.counts.needs_ims_access > 0 && (
            <Switch
              checked={imsAccess}
              onCheckedChange={setImsAccess}
              label={`Also give them IMS access on the core (${pv.counts.needs_ims_access} lack the ims session)`}
            />
          )}
          {link?.can_give_ims_access && pv.counts.needs_ims_access > 0 && (
            <p className="text-xs text-fg-muted">
              Adds the ims (and xcap) sessions to those subscribers on the
              core. Phones re-attach (toggle airplane mode) to get the new
              APN. Untick to leave the core untouched.
            </p>
          )}
          <div className="flex gap-1.5 text-xs">
            {(["all", "new", "existing", "other"] as const).map((k) => (
              <Button
                key={k}
                size="sm"
                variant={show === k ? "outline" : "ghost"}
                onClick={() => setShow(k)}
                title={
                  k === "other"
                    ? "Subscribers that are not IMS subscribers (no MSISDN, no keys) or in conflict"
                    : k === "all"
                      ? "Every subscriber on the core"
                      : statuses[k].explain
                }
              >
                {k === "all" ? "All" : k === "other" ? "Not importable" : statuses[k].word}
              </Button>
            ))}
          </div>
          <div className="max-h-[42vh] overflow-auto rounded-md border border-line">
            <Table>
              <thead>
                <tr>
                  <Th>IMSI</Th>
                  <Th>MSISDN</Th>
                  <Th>Result of an import</Th>
                </tr>
              </thead>
              <tbody>
                {visible.map((e) => (
                  <tr key={e.imsi} className={e.status === "not_eligible" ? "opacity-70" : undefined}>
                    <Td className="mono">{e.imsi}</Td>
                    <Td className="mono">{e.msisdns.join(", ") || "—"}</Td>
                    <Td>
                      <span className="inline-flex flex-wrap items-center gap-1.5">
                        <Badge tone={statuses[e.status].tone} title={statuses[e.status].explain}>
                          {e.status === "new"
                            ? "will be added"
                            : e.status === "existing"
                              ? "skipped (already there)"
                              : statuses[e.status].word}
                        </Badge>
                        {e.reason && (
                          <span className="text-[12.5px] text-warn" title={reasonExplain(e.reason)}>
                            {reasonWord(e.reason)}
                            {e.holder ? ` (${e.holder})` : ""}
                          </span>
                        )}
                        {e.needs_ims_access && (
                          <span className="text-xs text-fg-muted" title="No ims session on the core yet">
                            + IMS access
                          </span>
                        )}
                      </span>
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
        </div>
      )}
    </Dialog>
  );
}
