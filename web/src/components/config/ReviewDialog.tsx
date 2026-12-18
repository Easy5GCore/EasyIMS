import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { toast } from 'sonner'
import { AlertTriangle, CheckCircle2, FileDiff, ShieldAlert, XCircle } from 'lucide-react'
import { api, errorMessage, unwrap, type ComponentInfo } from '@/lib/api'
import { cn } from '@/lib/utils'
import { Badge, Button, Callout, Dialog, ErrorBox, Input, Spinner } from '@/components/ui'
import { DiffViewer } from '@/components/monaco/editors'
import { SideNav, SideNavLabel } from '@/components/layout/SidePanel'
import { JobSteps, JobSummary, useJob } from './JobProgress'
import { REBASED_NOTE, anyRebased, choiceFor, resolutionsFor, withChoice, type Choice, type Choices } from '@/lib/stalefile'

export function ReviewDialog({ component, open, onOpenChange, onJump, onOpenHistory }: { component: ComponentInfo; open: boolean; onOpenChange: (v: boolean) => void; onJump?: (path: string, line: number) => void; onOpenHistory?: () => void }) {
  const qc = useQueryClient()
  const [sel, setSel] = useState(0)
  const [reason, setReason] = useState('')
  const [choices, setChoices] = useState<Choices>({})
  const [jobId, setJobId] = useState<number>()

  const review = useQuery({
    queryKey: ['review', component.name],
    queryFn: () => unwrap(api.POST('/config/components/{component}/review', { params: { path: { component: component.name } } })),
    enabled: open && !jobId,
    gcTime: 0,
    staleTime: 0,
  })

  useEffect(() => {
    if (open) {
      setSel(0)
      setReason('')
      setChoices({})
      setJobId(undefined)
    }
  }, [open])

  const apply = useMutation({
    mutationFn: () =>
      unwrap(api.POST('/config/components/{component}/apply', { params: { path: { component: component.name } }, body: { reason: reason || undefined, resolutions: resolutionsFor(r?.files, choices) } })),
    onSuccess: (r) => setJobId(r.job_id),
    onError: (e) => toast.error(errorMessage(e)),
  })

  const job = useJob(jobId)
  const done = !!job.data?.finished_at

  useEffect(() => {
    if (!done || !job.data) return
    qc.invalidateQueries({ queryKey: ['components'] })
    qc.invalidateQueries({ queryKey: ['component', component.name] })
    qc.invalidateQueries({ queryKey: ['file', component.name] })
    qc.invalidateQueries({ queryKey: ['services'] })
    if (job.data.status === 'succeeded') toast.success(`${component.title} configuration applied`)
    else toast.error(`${component.title}: apply ${job.data.status.replace('_', ' ')}`, { description: job.data.error })
  }, [done, job.data, qc, component.name, component.title])

  const r = review.data
  const files = r?.files ?? []
  const f = files[Math.min(sel, Math.max(0, files.length - 1))]
  const v = r?.validation
  const blocked = v && !v.ok

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (!o && apply.isPending) return
        onOpenChange(o)
      }}
      full
      title={jobId ? `Applying ${component.title} configuration` : `Review changes · ${component.title}`}
      description={jobId ? 'Each step is recorded. A failure restores the previous files and restarts the services with them.' : 'Compare the draft with the live files, check validation, then apply.'}
      footer={
        jobId ? (
          <Button variant={done ? 'primary' : 'secondary'} onClick={() => onOpenChange(false)} disabled={!done}>
            {done ? 'Close' : 'Working…'}
          </Button>
        ) : (
          <>
            <Input placeholder="Reason for this change (recorded in the audit log)" value={reason} onChange={(e) => setReason(e.target.value)} className="mr-auto max-w-lg" />
            <Button variant="ghost" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button variant="primary" onClick={() => apply.mutate()} loading={apply.isPending} disabled={!r || !!blocked}>
              Apply {r?.action === 'restart' ? '& restart' : r?.action === 'reload' ? '& reload' : ''}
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
      ) : review.isLoading ? (
        <div className="grid h-full place-items-center">
          <div className="flex items-center gap-2 text-fg-muted">
            <Spinner /> Running validation…
          </div>
        </div>
      ) : review.error ? (
        <ErrorBox error={review.error} />
      ) : r ? (
        <div className="flex h-full min-h-0 flex-col gap-3">
          <div className="grid gap-3 lg:grid-cols-[1fr_1fr]">
            {v ? (
              v.ok ? (
                <Callout tone="ok" title="Validation passed">
                  <span className="mono">{v.command}</span> · {Math.round((v.duration ?? 0) / 1e6)} ms
                </Callout>
              ) : (
                <div className="rounded-md border border-err/30 bg-err-soft px-3 py-2 text-[12.5px]">
                  <p className="flex items-center gap-1.5 font-semibold text-err">
                    <XCircle className="size-4" /> Validation failed — this change can't be applied
                  </p>
                  {v.issues?.length ? (
                    <ul className="mt-1.5 space-y-1">
                      {v.issues.map((i, n) => (
                        <li key={n} className="mono text-[12px] text-fg">
                          {i.file && i.line ? (
                            <button className="text-accent hover:underline" onClick={() => onJump?.(i.file!, i.line!)}>
                              {i.file}:{i.line}
                            </button>
                          ) : null}{' '}
                          {i.message}
                        </li>
                      ))}
                    </ul>
                  ) : (
                    <pre className="mono mt-1.5 max-h-40 overflow-auto whitespace-pre-wrap text-[11.5px] text-fg-muted">{v.output}</pre>
                  )}
                </div>
              )
            ) : (
              <Callout tone="neutral" title="No native validator for this component">
                The files are checked for syntax where possible and the services are verified after the change.
              </Callout>
            )}
            {r.action !== 'none' ? (
              <Callout tone="warn" title={`${r.action === 'restart' ? 'Restarts' : 'Reloads'} ${r.units?.join(', ')}`}>
                {r.disruptive || 'The services are checked after the change and rolled back if they fail.'}
              </Callout>
            ) : (
              <Callout tone="info" title="No service restart needed" />
            )}
          </div>
          {anyRebased(files) && (
            <Callout tone="info" title="Your edits were merged onto a change made outside EasyIMS">
              {REBASED_NOTE}
              {onOpenHistory && (
                <>
                  {' '}
                  <button
                    className="text-accent hover:underline"
                    onClick={() => {
                      onOpenChange(false)
                      onOpenHistory()
                    }}
                  >
                    Open the history
                  </button>
                </>
              )}
            </Callout>
          )}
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
                  <FileDiff className={cn('size-3.5 shrink-0', x.conflict ? 'text-warn' : 'text-fg-subtle')} />
                  <SideNavLabel name={x.rel} title={x.path} className="mono text-[12px]" />
                  <span className="mono shrink-0 text-[11px] text-ok">+{x.added}</span>
                  <span className="mono shrink-0 text-[11px] text-err">−{x.removed}</span>
                </button>
              ))}
            </SideNav>
            <div className="min-w-0 flex-1">
              {f ? (
                <div className="flex h-full flex-col">
                  <div className="flex items-center gap-2 border-b border-line px-3 py-1.5 text-[12px] text-fg-muted">
                    <span className="mono">{f.path}</span>
                    {f.new && <Badge tone="accent">new file</Badge>}
                    {f.delete && <Badge tone="err">deleted</Badge>}
                    {f.conflict && (
                      <Badge tone="warn">
                        <AlertTriangle className="size-3" /> changed outside EasyIMS
                      </Badge>
                    )}
                    <span className="ml-auto">live ← → draft</span>
                  </div>
                  {f.rebased && !f.conflicts?.length && (
                    <div className="border-b border-info/30 bg-info-soft px-3 py-1.5 text-[12.5px] text-fg">{REBASED_NOTE}</div>
                  )}
                  {!!f.conflicts?.length && (
                    <ConflictChoices
                      path={f.path}
                      conflicts={f.conflicts}
                      choices={choices}
                      onChoose={(id, c) => setChoices((x) => withChoice(x, f.path, id, c))}
                    />
                  )}
                  <div className="min-h-0 flex-1">
                    <DiffViewer original={f.original} modified={f.modified} language={f.language} path={f.path} />
                  </div>
                </div>
              ) : (
                <div className="grid h-full place-items-center text-fg-muted">
                  <CheckCircle2 className="size-5" />
                </div>
              )}
            </div>
          </div>
        </div>
      ) : null}
    </Dialog>
  )
}

type ReviewConflict = { id: string; line: number; live: string; mine: string; delete?: boolean }

/**
 * ConflictChoices: both the live file (a hand edit) and the draft changed
 * these lines. Each conflict keeps the live lines unless the admin chooses
 * their own edit.
 */
function ConflictChoices({
  path,
  conflicts,
  choices,
  onChoose,
}: {
  path: string
  conflicts: ReviewConflict[]
  choices: Choices
  onChoose: (id: string, c: Choice) => void
}) {
  return (
    <div className="max-h-[45%] space-y-2 overflow-auto border-b border-warn/30 bg-warn-soft px-3 py-2 text-[12.5px]">
      <p className="flex items-center gap-1.5 text-fg">
        <ShieldAlert className="size-4 shrink-0 text-warn" />
        This file was changed outside EasyIMS after you started editing, on lines you also changed. Choose what each place becomes; keeping the live lines keeps the hand edit.
      </p>
      {conflicts.map((c) => {
        const pick = choiceFor(choices, path, c.id)
        return (
          <div key={c.id} className="rounded-md border border-line bg-surface p-2">
            <p className="mb-1 text-[11.5px] text-fg-muted">{c.delete ? 'Your draft removes this file' : `Near line ${c.line} of the file you started from`}</p>
            <div className="grid gap-2 md:grid-cols-2">
              {(['live', 'mine'] as const).map((k) => (
                <label
                  key={k}
                  className={cn('block cursor-pointer rounded-md border px-2 py-1.5', pick === k ? 'border-accent bg-accent-soft' : 'border-line hover:bg-surface-2')}
                >
                  <span className="flex items-center gap-2 font-medium text-fg">
                    <input type="radio" name={`${path}:${c.id}`} checked={pick === k} onChange={() => onChoose(c.id, k)} />
                    {k === 'live' ? (c.delete ? 'Keep the file' : 'Keep the live lines (hand edit)') : c.delete ? 'Remove the file' : 'Use my edit'}
                  </span>
                  <pre className="mono mt-1 max-h-28 overflow-auto whitespace-pre-wrap text-[11.5px] text-fg-muted">{(k === 'live' ? c.live : c.mine) || '(nothing)'}</pre>
                </label>
              ))}
            </div>
          </div>
        )
      })}
    </div>
  )
}
