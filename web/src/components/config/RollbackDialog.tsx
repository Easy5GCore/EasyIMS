import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { toast } from 'sonner'
import { AlertTriangle, FileDiff, KeyRound, RefreshCw, RotateCcw, ShieldAlert, XCircle } from 'lucide-react'
import { api, errorMessage, unwrap, type Schemas } from '@/lib/api'
import { cn, fmtRelative, fmtTime } from '@/lib/utils'
import { actionSuffix, expectFrom, rollbackBlocked } from '@/lib/history'
import { Badge, Button, Callout, Dialog, ErrorBox, Input, Spinner } from '@/components/ui'
import { DiffViewer } from '@/components/monaco/editors'
import { SideNav, SideNavLabel } from '@/components/layout/SidePanel'
import { JobSteps, JobSummary, useJob } from './JobProgress'

type Preview = Schemas['RollbackPreview']
type Validation = Schemas['ValidateResponse']

export interface RollbackTarget {
  revision?: number
  version?: number
}

function ValidationResult({ v }: { v?: Validation }) {
  if (!v) {
    return (
      <Callout tone="neutral" title="No native validator for this component">
        The files are written as recorded and the services are verified after the change.
      </Callout>
    )
  }
  if (v.ok) {
    return (
      <Callout tone="ok" title="Validation passed">
        <span className="mono">{v.command}</span> · {Math.round((v.duration ?? 0) / 1e6)} ms
      </Callout>
    )
  }
  return (
    <div className="rounded-md border border-err/30 bg-err-soft px-3 py-2 text-[12.5px]">
      <p className="flex items-center gap-1.5 font-semibold text-err">
        <XCircle className="size-4" /> Validation failed: this version can't be applied, nothing will be changed
      </p>
      {v.issues?.length ? (
        <ul className="mt-1.5 space-y-1">
          {v.issues.map((i, n) => (
            <li key={n} className="mono text-[12px] text-fg">
              {i.file}
              {i.line ? `:${i.line}` : ''} {i.message}
            </li>
          ))}
        </ul>
      ) : (
        <pre className="mono mt-1.5 max-h-40 overflow-auto whitespace-pre-wrap text-[11.5px] text-fg-muted">{v.output}</pre>
      )}
    </div>
  )
}

/**
 * One dialog for a rollback: the diff from the live files to the target
 * (secrets masked), its native validation, what restarts, the explicit
 * choices for changes EasyIMS didn't make, then the job's progress.
 */
export function RollbackDialog({
  component,
  title,
  target,
  label,
  open,
  onOpenChange,
  onDone,
}: {
  component: string
  title: string
  target: RollbackTarget
  /** "version #12" or "revision #40 of pcscf.cfg" */
  label: string
  open: boolean
  onOpenChange: (v: boolean) => void
  onDone?: () => void
}) {
  const qc = useQueryClient()
  const [sel, setSel] = useState(0)
  const [reason, setReason] = useState('')
  const [overwriteExternal, setOverwriteExternal] = useState(false)
  const [draft, setDraft] = useState<'keep' | 'discard'>()
  const [jobId, setJobId] = useState<number>()
  const [submitError, setSubmitError] = useState<string>()

  const preview = useQuery({
    queryKey: ['rollback-preview', component, target.revision, target.version],
    queryFn: () => unwrap(api.POST('/config/components/{component}/rollback/preview', { params: { path: { component } }, body: target })),
    enabled: open && !jobId,
    gcTime: 0,
    staleTime: 0,
    retry: false,
  })

  useEffect(() => {
    if (open) {
      setSel(0)
      setReason('')
      setOverwriteExternal(false)
      setDraft(undefined)
      setJobId(undefined)
      setSubmitError(undefined)
    }
  }, [open])

  const p: Preview | undefined = preview.data
  const rollback = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/config/components/{component}/rollback', {
          params: { path: { component } },
          body: {
            ...target,
            reason: reason || undefined,
            expect: expectFrom(p?.files ?? []),
            overwrite_external: overwriteExternal || undefined,
            draft,
          },
        }),
      ),
    onSuccess: (r) => setJobId(r.job_id),
    // Nothing was applied: say why here, where the admin is looking.
    onError: (e) => setSubmitError(errorMessage(e)),
  })

  const job = useJob(jobId)
  const done = !!job.data?.finished_at
  useEffect(() => {
    if (!done || !job.data) return
    for (const k of ['components', 'component', 'file', 'services', 'versions', 'revisions', 'revision']) qc.invalidateQueries({ queryKey: [k] })
    if (job.data.status === 'succeeded') {
      toast.success(`${title} rolled back to ${label}`)
      onDone?.()
    } else toast.error(`${title}: rollback ${job.data.status.replace('_', ' ')}`, { description: job.data.error })
  }, [done, job.data, qc, title, label, onDone])

  const files = p?.files ?? []
  const f = files[Math.min(sel, Math.max(0, files.length - 1))]
  const blocked = p ? rollbackBlocked(p, { overwriteExternal, draft }) : 'Checking…'
  const external = files.filter((x) => x.external)

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (!o && rollback.isPending) return
        onOpenChange(o)
      }}
      full
      title={jobId ? `Rolling ${title} back to ${label}` : `Roll ${title} back to ${label}`}
      description={
        jobId
          ? 'Each step is recorded. A failure restores the files as they were and restarts the services with them.'
          : 'Compare the live files with that version, check validation, then roll back. The rollback is recorded as a new version; the history is never rewritten.'
      }
      footer={
        jobId ? (
          <Button variant={done ? 'primary' : 'secondary'} onClick={() => onOpenChange(false)} disabled={!done}>
            {done ? 'Close' : 'Working…'}
          </Button>
        ) : (
          <>
            <Input placeholder="Reason for the rollback (recorded in the audit log)" value={reason} onChange={(e) => setReason(e.target.value)} className="mr-auto max-w-lg" />
            <Button variant="ghost" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button variant="primary" onClick={() => rollback.mutate()} loading={rollback.isPending} disabled={!!blocked} title={blocked || undefined}>
              <RotateCcw className="size-3.5" /> Roll back{actionSuffix(p?.action)}
            </Button>
          </>
        )
      }
    >
      {jobId ? (
        <div className="mx-auto max-w-2xl">
          {job.data ? (
            <>
              <div className="mb-3 flex items-center justify-between gap-3">
                <JobSummary job={job.data} />
                <Link to="/jobs/$id" params={{ id: String(job.data.id) }} className="text-[12.5px] text-accent hover:underline" onClick={() => onOpenChange(false)}>
                  Full log and file diffs
                </Link>
              </div>
              <JobSteps job={job.data} />
              {job.data.error && <ErrorBox error={job.data.error} className="mt-3" />}
            </>
          ) : (
            <Spinner />
          )}
        </div>
      ) : preview.isLoading ? (
        <div className="grid h-full place-items-center">
          <div className="flex items-center gap-2 text-fg-muted">
            <Spinner /> Reading the live files and validating {label}…
          </div>
        </div>
      ) : preview.error ? (
        <ErrorBox error={preview.error} />
      ) : p ? (
        <div className="flex h-full min-h-0 flex-col gap-3">
          {submitError && (
            <div className="flex items-start gap-3 rounded-md border border-err/30 bg-err-soft px-3 py-2 text-[12.5px]">
              <XCircle className="mt-0.5 size-4 shrink-0 text-err" />
              <p className="flex-1 text-fg">
                <span className="font-semibold">Nothing was rolled back.</span> {submitError}
              </p>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => {
                  setSubmitError(undefined)
                  setOverwriteExternal(false)
                  setDraft(undefined)
                  preview.refetch()
                }}
              >
                <RefreshCw className="size-3.5" /> Check again
              </Button>
            </div>
          )}
          <p className="text-[12.5px] text-fg-muted">
            {label} was recorded {fmtRelative(p.target_at)} ({fmtTime(p.target_at)}).{' '}
            {p.unchanged.length > 0 && `${p.unchanged.length} file${p.unchanged.length === 1 ? '' : 's'} already match${p.unchanged.length === 1 ? 'es' : ''} it. `}
            {!!p.untracked?.length && `Not recorded at that version and left as they are: ${p.untracked.join(', ')}.`}
          </p>
          {p.blockers?.length ? (
            <Callout tone="err" title="This rollback can't run">
              <ul className="list-disc space-y-0.5 pl-4">
                {p.blockers.map((b) => (
                  <li key={b}>{b}</li>
                ))}
              </ul>
            </Callout>
          ) : null}
          {files.length > 0 && (
            <div className="grid gap-3 lg:grid-cols-[1fr_1fr]">
              {p.missing_secrets?.length ? (
                <Callout tone="err" title="Validation skipped">
                  The version needs secrets that are no longer stored, so it can't be staged for validation.
                </Callout>
              ) : (
                <ValidationResult v={p.validation} />
              )}
              {p.action !== 'none' ? (
                <Callout tone="warn" title={`${p.action === 'restart' ? 'Restarts' : 'Reloads'} ${p.units.join(', ')}`}>
                  {p.disruptive || 'The services are checked after the change and the files restored if they fail.'}
                </Callout>
              ) : (
                <Callout tone="info" title="No service restart needed" />
              )}
            </div>
          )}
          {p.external && (
            <div className="rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-[12.5px]">
              <div className="flex items-start gap-3">
                <ShieldAlert className="mt-0.5 size-4 shrink-0 text-warn" />
                <div className="flex-1 text-fg">
                  <p className="font-medium">Changes made outside EasyIMS would be overwritten</p>
                  <ul className="mt-1 space-y-0.5">
                    {external.map((x) => (
                      <li key={x.path} className="text-fg-muted">
                        <span className="mono text-fg">{x.rel}</span>{' '}
                        {x.unrecorded ? "was changed on disk and isn't in the history yet; it is saved there before the rollback." : 'was last changed outside EasyIMS (kept in the history).'}
                      </li>
                    ))}
                  </ul>
                </div>
                <label className="flex shrink-0 items-center gap-2 text-fg">
                  <input type="checkbox" checked={overwriteExternal} onChange={(e) => setOverwriteExternal(e.target.checked)} /> Overwrite them
                </label>
              </div>
            </div>
          )}
          {!!p.draft_files?.length && (
            <div className="rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-[12.5px]">
              <div className="flex items-start gap-3">
                <AlertTriangle className="mt-0.5 size-4 shrink-0 text-warn" />
                <div className="flex-1 text-fg">
                  <p className="font-medium">
                    The draft has unapplied edits to <span className="mono">{p.draft_files.join(', ')}</span>
                  </p>
                  <div className="mt-1.5 flex flex-wrap gap-x-5 gap-y-1">
                    <label className="flex items-center gap-2">
                      <input type="radio" name="rollback-draft" checked={draft === 'discard'} onChange={() => setDraft('discard')} /> Discard those edits
                    </label>
                    <label className="flex items-center gap-2">
                      <input type="radio" name="rollback-draft" checked={draft === 'keep'} onChange={() => setDraft('keep')} /> Keep them in the draft (flagged as changed on disk at the next review)
                    </label>
                  </div>
                </div>
              </div>
            </div>
          )}
          {(!!p.secrets?.length || !!p.other_draft_files?.length) && (
            <div className="flex flex-wrap gap-x-5 gap-y-1 text-[12px] text-fg-muted">
              {!!p.secrets?.length && (
                <span className="flex items-center gap-1.5">
                  <KeyRound className="size-3.5" /> {p.secrets.length} secret{p.secrets.length === 1 ? ' is' : 's are'} written with the value stored now (secret values aren't versioned).
                </span>
              )}
              {!!p.other_draft_files?.length && <span>Draft edits to {p.other_draft_files.join(', ')} aren't affected and stay in the draft.</span>}
            </div>
          )}
          {files.length > 0 && (
            <div className="flex min-h-0 flex-1 overflow-hidden rounded-md border border-line">
              <SideNav count={files.length} className="border-r border-line bg-surface-2/50">
                {files.map((x, i) => (
                  <button
                    key={x.path}
                    onClick={() => setSel(i)}
                    aria-current={i === sel ? 'true' : undefined}
                    title={x.path}
                    className={cn('flex w-full items-center gap-2 border-b border-line/60 px-3 py-2 text-left', i === sel ? 'bg-surface-3' : 'hover:bg-surface-2')}
                  >
                    <FileDiff className={cn('size-3.5 shrink-0', x.external || x.in_draft ? 'text-warn' : 'text-fg-subtle')} />
                    <SideNavLabel name={x.rel} title={x.path} className="mono text-[12px]" />
                    {x.delete && <Badge tone="warn" className="shrink-0">removed</Badge>}
                    <span className="mono shrink-0 text-[11px] text-ok">+{x.added}</span>
                    <span className="mono shrink-0 text-[11px] text-err">−{x.removed}</span>
                  </button>
                ))}
              </SideNav>
              <div className="min-w-0 flex-1">
                {f && (
                  <div className="flex h-full flex-col">
                    <div className="flex items-center gap-2 border-b border-line px-3 py-1.5 text-[12px] text-fg-muted">
                      <span className="mono">{f.path}</span>
                      {f.new && <Badge tone="accent">re-created</Badge>}
                      {f.delete && <Badge tone="warn">removed by the rollback</Badge>}
                      {f.external && <Badge tone="warn">changed outside EasyIMS</Badge>}
                      {f.in_draft && <Badge tone="warn">in draft</Badge>}
                      <span className="ml-auto">live ← → revision #{f.revision_id}</span>
                    </div>
                    <div className="min-h-0 flex-1">
                      <DiffViewer original={f.original} modified={f.modified} language={f.language} path={`/rollback${f.path}`} />
                    </div>
                  </div>
                )}
              </div>
            </div>
          )}
        </div>
      ) : null}
    </Dialog>
  )
}
