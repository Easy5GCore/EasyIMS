import { lazy, Suspense, useEffect, useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation } from "@tanstack/react-query";
import { CheckCircle2, Play, RefreshCw, XCircle } from "lucide-react";
import { api, unwrap, type Schemas } from "@/lib/api";
import {
  Badge,
  Button,
  Card,
  CardHeader,
  Dialog,
  ErrorBox,
  Spinner,
  Table,
  Td,
  Th,
} from "@/components/ui";
import { JobSteps, JobSummary, useJob } from "@/components/config/JobProgress";

// The review and deploy steps of a site deployment, shared by IMS setup
// and the PSTN Breakout page: both deploy the saved IMS site.

const DiffViewer = lazy(() =>
  import("@/components/monaco/editors").then((m) => ({
    default: m.DiffViewer,
  })),
);

type Site = Schemas["Site"];
type Preview = Schemas["Preview"];
type PreviewFile = Schemas["PreviewFile"];

const statusTone = {
  new: "info",
  changed: "warn",
  unchanged: "neutral",
  delete: "err",
  conflict: "err",
} as const;

const editsLabel: Record<string, string> = {
  kept: "your edits kept",
  merged: "your edits merged in",
  overwrite: "your edits replaced",
  conflict: "conflicts with your edits",
};

/**
 * ReviewStep renders and validates the site (POST /ims/site/preview), lists
 * the files it would write, and asks for confirmation before onDeploy.
 */
export function ReviewStep({
  site,
  canDeploy,
  deploying,
  onDeploy,
  confirmTitle = "Deploy the IMS core?",
  confirmDescription = "Creates the databases, writes the files above and (re)starts the IMS services. Calls in progress are dropped.",
  error,
}: {
  site: Site;
  canDeploy: boolean;
  deploying: boolean;
  onDeploy: (overwrite: string[]) => void;
  confirmTitle?: string;
  confirmDescription?: string;
  /** Why the deployment was refused, shown next to the Deploy button. */
  error?: unknown;
}) {
  const [overwrite, setOverwrite] = useState<string[]>([]);
  const preview = useMutation({
    mutationFn: (s: Site) =>
      unwrap(
        api.POST("/ims/site/preview", {
          params: {
            query: {
              validate: true,
              ...(overwrite.length ? { overwrite } : {}),
            },
          },
          body: s,
        }),
      ),
  });
  const [open, setOpen] = useState<PreviewFile>();
  const [confirm, setConfirm] = useState(false);
  const key = JSON.stringify(site) + overwrite.join(",");
  useEffect(() => {
    preview.mutate(site);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key]);
  const p: Preview | undefined = preview.data;
  const valid = p?.validation.every((v) => !v.error && v.result?.ok) ?? false;
  const counts = useMemo(() => {
    const c = { new: 0, changed: 0, unchanged: 0, delete: 0, conflict: 0 };
    p?.files.forEach((f) => (c[f.status as keyof typeof c] += 1));
    return c;
  }, [p]);

  return (
    <div className="space-y-4">
      <ErrorBox error={preview.error} />
      {preview.isPending && (
        <Card className="flex items-center gap-3 px-4 py-6 text-[13px] text-fg-muted">
          <Spinner /> Rendering the configuration and checking it with kamailio
          -c…
        </Card>
      )}
      {p && !preview.isPending && (
        <>
          <Card>
            <CardHeader
              title="Validation"
              actions={
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => preview.mutate(site)}
                >
                  <RefreshCw className="size-3.5" /> Re-run
                </Button>
              }
            />
            <div className="divide-y divide-line">
              {p.validation.map((v) => (
                <div key={v.component} className="px-4 py-2.5">
                  <div className="flex items-center gap-2 text-[13px]">
                    {!v.error && v.result?.ok ? (
                      <CheckCircle2 className="size-4 text-ok" />
                    ) : (
                      <XCircle className="size-4 text-err" />
                    )}
                    <span className="font-medium uppercase">{v.component}</span>
                    <span className="mono text-[12px] text-fg-subtle">
                      {v.result?.command}
                    </span>
                  </div>
                  {(v.error || !v.result?.ok) && (
                    <pre className="mono mt-2 max-h-60 overflow-auto rounded bg-bg p-2 text-[12px] whitespace-pre-wrap text-err">
                      {v.error || v.result?.output}
                    </pre>
                  )}
                </div>
              ))}
            </div>
          </Card>
          <Card>
            <CardHeader
              title="Files"
              description={`${counts.new} new · ${counts.changed} changed · ${counts.unchanged} unchanged${counts.conflict ? ` · ${counts.conflict} in conflict` : ""}. Your own edits to these files are kept and merged with the new configuration; existing files are kept in the revision history and restored if the deployment fails.`}
            />
            <Table>
              <thead>
                <tr>
                  <Th>File</Th>
                  <Th>Component</Th>
                  <Th>Status</Th>
                  <Th className="text-right">Lines</Th>
                </tr>
              </thead>
              <tbody>
                {p.files.map((f) => (
                  <tr
                    key={f.path}
                    className="cursor-pointer hover:bg-surface-2"
                    onClick={() => setOpen(f)}
                  >
                    <Td className="mono text-[12.5px]">{f.path}</Td>
                    <Td>{f.component}</Td>
                    <Td>
                      <Badge
                        tone={
                          statusTone[f.status as keyof typeof statusTone] ??
                          "neutral"
                        }
                      >
                        {f.status}
                      </Badge>
                      {f.edits && (
                        <span className="ml-2 text-xs text-fg-muted">
                          {editsLabel[f.edits] ?? f.edits}
                        </span>
                      )}
                      {f.status === "conflict" && (
                        <div className="mt-1 space-y-1">
                          {(f.conflicts ?? []).map((c) => (
                            <div
                              key={c}
                              className="mono text-[11.5px] text-err"
                            >
                              {c}
                            </div>
                          ))}
                          <Button
                            size="sm"
                            variant="outline"
                            onClick={(e) => {
                              e.stopPropagation();
                              setOverwrite((o) => [...o, f.path]);
                            }}
                          >
                            Replace my edits with the new version
                          </Button>
                        </div>
                      )}
                    </Td>
                    <Td className="mono text-right text-[12px]">
                      {f.added > 0 && (
                        <span className="text-ok">+{f.added}</span>
                      )}{" "}
                      {f.removed > 0 && (
                        <span className="text-err">−{f.removed}</span>
                      )}
                    </Td>
                  </tr>
                ))}
              </tbody>
            </Table>
          </Card>
          <ErrorBox error={error} />
          <div className="flex items-center justify-end gap-3">
            {!valid && (
              <span className="text-[12.5px] text-err">
                Fix the validation errors first.
              </span>
            )}
            {!canDeploy && (
              <span className="text-[12.5px] text-fg-muted">
                Deploying needs config.write and all prerequisites installed.
              </span>
            )}
            <Button
              disabled={!valid || !canDeploy || !p.ready}
              loading={deploying}
              onClick={() => setConfirm(true)}
            >
              <Play className="size-4" /> Deploy
            </Button>
          </div>
        </>
      )}
      <Dialog
        open={!!open}
        onOpenChange={(v) => !v && setOpen(undefined)}
        title={open?.path}
        description={open ? `${open.component} · ${open.status}` : undefined}
        full
      >
        {open && (
          <div className="h-[70vh]">
            <Suspense fallback={<Spinner />}>
              <DiffViewer
                original={open.original}
                modified={open.modified}
                language={open.language}
                path={open.path}
              />
            </Suspense>
          </div>
        )}
      </Dialog>
      <Dialog
        open={confirm}
        onOpenChange={setConfirm}
        title={confirmTitle}
        description={confirmDescription}
        footer={
          <>
            <Button variant="ghost" onClick={() => setConfirm(false)}>
              Cancel
            </Button>
            <Button
              onClick={() => {
                setConfirm(false);
                onDeploy(overwrite);
              }}
            >
              Deploy
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-fg-muted">
          If any step fails, the previous files are put back and the services
          restarted.
        </p>
      </Dialog>
    </div>
  );
}

/** DeployStep follows the deployment job; successText is shown when it succeeds. */
export function DeployStep({
  jobId,
  onBack,
  successText = "The IMS core is running.",
}: {
  jobId?: number;
  onBack: () => void;
  successText?: string;
}) {
  const { data: job } = useJob(jobId);
  if (!job) return <Spinner />;
  const done = !!job.finished_at;
  return (
    <Card>
      <CardHeader
        title={job.title}
        actions={
          <>
            <JobSummary job={job} />
            <Link
              to="/jobs/$id"
              params={{ id: String(job.id) }}
              className="text-[12.5px] text-accent hover:underline"
            >
              Full log and file diffs
            </Link>
          </>
        }
      />
      <div className="p-3">
        <JobSteps job={job} />
      </div>
      {done && (
        <div className="flex items-center justify-between border-t border-line px-4 py-3 text-[13px]">
          {job.status === "succeeded" ? (
            <span className="text-ok">{successText}</span>
          ) : (
            <span className="text-err">
              {job.error ||
                "The deployment failed; the previous configuration was restored."}
            </span>
          )}
          <div className="flex gap-2">
            {job.status !== "succeeded" && (
              <Button variant="outline" size="sm" onClick={onBack}>
                Back to review
              </Button>
            )}
            <Link to="/services">
              <Button size="sm" variant="secondary">
                Services
              </Button>
            </Link>
          </div>
        </div>
      )}
    </Card>
  );
}
