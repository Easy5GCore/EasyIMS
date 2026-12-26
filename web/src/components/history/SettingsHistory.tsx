import { useEffect, useState, useSyncExternalStore } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { toast } from 'sonner'
import { CheckCircle2, FileDiff, History, KeyRound, Lock, RotateCcw, ShieldAlert, XCircle } from 'lucide-react'
import { api, errorMessage, unwrap, type Schemas } from '@/lib/api'
import { cn, fmtRelative, fmtTime } from '@/lib/utils'
import { countdown, markChangeMine, settingsRollbackBlocked, settingsSource, type SettingsKind } from '@/lib/history'
import { Badge, Button, Callout, Dialog, Empty, ErrorBox, Input, Segmented, Spinner } from '@/components/ui'
import { DiffViewer } from '@/components/monaco/editors'
import { SideNav, SideNavLabel } from '@/components/layout/SidePanel'
import { JobSteps, useJob } from '@/components/config/JobProgress'
import { useLiveQuery } from '@/lib/live'

type Version = Schemas['HistoryVersion']
type Preview = Schemas['HistoryPreview']
type Result = Schemas['HistoryRollbackResult']

const emptyText: Record<SettingsKind, string> = {
  site: 'A version is recorded at every IMS or PSTN deployment, service-address change and rollback.',
  network: 'A version is recorded each time a network change is confirmed.',
  tracing: 'A version is recorded each time the trace retention is saved.',
  logship: 'A version is recorded each time a log shipping destination is added, changed or removed.',
  auth: 'A version is recorded each time the sign-in policy is saved.',
  packetcore: 'A version is recorded each time the packet core profile is saved.',
  chargingrecords: 'A version is recorded each time the charging record retention is saved.',
  callrecords: 'A version is recorded each time the call record retention is saved.',
}

// Network changes whose confirmation a history dialog shows: the Network
// page doesn't prompt for them a second time.
const followed = new Set<string>()
const followers = new Set<() => void>()
const notifyFollowers = () => followers.forEach((f) => f())

/** useNetworkTxFollowed: whether a history dialog shows this change's confirmation. */
export function useNetworkTxFollowed(id?: string) {
  return useSyncExternalStore(
    (f) => {
      followers.add(f)
      return () => followers.delete(f)
    },
    () => !!id && followed.has(id),
  )
}

/** The History button for a page header: opens the settings' history. */
export function HistoryButton({ kind, label = 'History' }: { kind: SettingsKind; label?: string }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button variant="outline" size="sm" onClick={() => setOpen(true)} title="Earlier versions of these settings, with one-click rollback">
        <History className="size-3.5" /> {label}
      </Button>
      {open && <SettingsHistoryDialog kind={kind} open onOpenChange={setOpen} />}
    </>
  )
}

/** A version's settings: what it changed, or how it differs from now. */
function VersionDiff({ kind, id }: { kind: SettingsKind; id: number }) {
  const [mode, setMode] = useState<'changed' | 'now'>('changed')
  const d = useQuery({
    queryKey: ['history', kind, 'version', id],
    queryFn: () => unwrap(api.GET('/history/{kind}/versions/{id}', { params: { path: { kind, id } } })),
  })
  if (d.isLoading) return <Spinner className="m-6" />
  if (d.error) return <ErrorBox error={d.error} className="m-4" />
  if (!d.data) return null
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex items-center gap-3 border-b border-line px-4 py-2 text-[12px] text-fg-muted">
        <Segmented
          value={mode}
          onChange={setMode}
          options={[
            { value: 'changed', label: 'What it changed' },
            { value: 'now', label: 'Compared with now' },
          ]}
        />
        <span>{mode === 'changed' ? (d.data.previous ? 'the version before it ← → this version' : 'the first version recorded') : 'this version ← → in force now'}</span>
      </div>
      <div className="min-h-0 flex-1">
        <DiffViewer
          original={mode === 'changed' ? d.data.previous : d.data.value}
          modified={mode === 'changed' ? d.data.value : d.data.current}
          language="json"
          path={`/history/${kind}/${id}/${mode}.json`}
        />
      </div>
    </div>
  )
}

export function SettingsHistoryDialog({ kind, open, onOpenChange }: { kind: SettingsKind; open: boolean; onOpenChange: (v: boolean) => void }) {
  const list = useQuery({
    queryKey: ['history', kind],
    queryFn: () => unwrap(api.GET('/history/{kind}', { params: { path: { kind } } })),
  })
  const [sel, setSel] = useState<number>()
  const [target, setTarget] = useState<Version>()
  const versions = list.data?.versions ?? []
  const v = versions.find((x) => x.id === sel) ?? versions[0]
  const src = v ? settingsSource(v.source) : undefined
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      full
      title={`History: ${list.data?.title ?? ''}`}
      description={
        list.data?.confirm
          ? 'Every version is kept. A rollback is checked like a new change, then reverted unless you confirm it in time.'
          : 'Every version is kept. A rollback is checked like saving the settings, and recorded as a new version.'
      }
    >
      {list.isLoading ? (
        <Spinner className="m-6" />
      ) : list.error ? (
        <ErrorBox error={list.error} />
      ) : !versions.length ? (
        <Empty icon={<History className="size-6" />} title="No versions yet">
          {emptyText[kind]}
        </Empty>
      ) : (
        <div className="flex h-full min-h-0 flex-col gap-3">
          {!list.data?.can_rollback && (
            <p className="flex items-center gap-1.5 text-[12.5px] text-fg-muted">
              <Lock className="size-3.5" /> Read-only: rolling back needs the permission to change these settings.
            </p>
          )}
          <div className="flex min-h-0 flex-1 overflow-hidden rounded-md border border-line">
            <SideNav title="Versions" label="version list" count={versions.length} auto={false} defaultWidth={320} min={248} className="border-r border-line">
              {versions.map((x) => {
                const s = settingsSource(x.source)
                return (
                  <button
                    key={x.id}
                    onClick={() => setSel(x.id)}
                    aria-current={v?.id === x.id ? 'true' : undefined}
                    className={cn('block w-full border-b border-line/60 px-3 py-2 text-left', v?.id === x.id ? 'bg-surface-3' : 'hover:bg-surface-2')}
                  >
                    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                      <span className="mono text-[12px] text-fg">#{x.id}</span>
                      <Badge tone={s.tone}>{s.label}</Badge>
                      {x.current && <Badge tone="ok">current</Badge>}
                      <span className="ml-auto shrink-0 text-[11.5px] text-fg-subtle" title={fmtTime(x.created)}>
                        {fmtRelative(x.created)}
                      </span>
                    </div>
                    <p className="mt-0.5 truncate text-[12px] text-fg-muted">{[x.actor_name, x.summary].filter(Boolean).join(' · ') || '—'}</p>
                  </button>
                )
              })}
            </SideNav>
            {v && src && (
              <div className="flex min-w-0 flex-1 flex-col">
                <div className="flex flex-wrap items-start gap-3 border-b border-line px-4 py-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <h3 className="text-[14px] font-semibold">Version #{v.id}</h3>
                      <Badge tone={src.tone}>{src.label}</Badge>
                      {v.current && <Badge tone="ok">current</Badge>}
                    </div>
                    <p className="mt-0.5 text-[12.5px] text-fg-muted">
                      {fmtTime(v.created)} ({fmtRelative(v.created)}){v.actor_name ? ` · ${v.actor_name}` : ''}
                      {v.job_id ? (
                        <>
                          {' · '}
                          <Link to="/jobs/$id" params={{ id: String(v.job_id) }} className="text-accent hover:underline">
                            job #{v.job_id}
                          </Link>
                        </>
                      ) : null}
                    </p>
                    {v.summary && <p className="mt-0.5 text-[12.5px] text-fg">{v.summary}</p>}
                  </div>
                  {list.data?.can_rollback && (
                    <Button variant="primary" size="sm" onClick={() => setTarget(v)} title={v.current ? 'Check whether anything differs from this version' : undefined}>
                      <RotateCcw className="size-3.5" /> Roll back to this version
                    </Button>
                  )}
                </div>
                <div className="min-h-0 flex-1">
                  <VersionDiff key={v.id} kind={kind} id={v.id} />
                </div>
              </div>
            )}
          </div>
        </div>
      )}
      {target && (
        <SettingsRollbackDialog
          kind={kind}
          version={target}
          title={list.data?.title ?? ''}
          onClose={() => setTarget(undefined)}
          onDone={() => void list.refetch()}
        />
      )}
    </Dialog>
  )
}

function List({ items, className }: { items: string[]; className?: string }) {
  return (
    <ul className={cn('mt-1 list-disc space-y-0.5 pl-5', className)}>
      {items.map((x, i) => (
        <li key={i}>{x}</li>
      ))}
    </ul>
  )
}

/** The rollback: preview, checks, confirmation, then the change's progress. */
function SettingsRollbackDialog({
  kind,
  version,
  title,
  onClose,
  onDone,
}: {
  kind: SettingsKind
  version: Version
  title: string
  onClose: () => void
  onDone: () => void
}) {
  const qc = useQueryClient()
  const [result, setResult] = useState<Result>()
  const preview = useQuery({
    queryKey: ['history', kind, 'preview', version.id],
    queryFn: () => unwrap(api.POST('/history/{kind}/versions/{id}/preview', { params: { path: { kind, id: version.id } } })),
    gcTime: 0,
    // Previewing the IMS configuration runs every component's check: only
    // when asked, not on refocus or after the rollback started.
    enabled: !result,
    refetchOnWindowFocus: false,
  })
  const [ack, setAck] = useState(false)
  const [draft, setDraft] = useState<'' | 'keep' | 'replace'>('')
  const [reason, setReason] = useState('')
  const [fileSel, setFileSel] = useState(0)
  const run = useMutation({
    mutationFn: (p: Preview) =>
      unwrap(
        api.POST('/history/{kind}/versions/{id}/rollback', {
          params: { path: { kind, id: version.id } },
          body: { expect: p.expect, reason: reason || undefined, acknowledge: ack || undefined, draft: draft || undefined },
        }),
      ),
    onSuccess: (r) => {
      if (r.site_tx) markChangeMine(r.site_tx.id)
      if (r.network_tx) markChangeMine(r.network_tx.id)
      setResult(r)
      onDone()
      void qc.invalidateQueries()
      if (r.status === 'done') toast.success(`${title}: rolled back to version #${version.id}`)
    },
  })
  const p = preview.data
  const blocked = p ? settingsRollbackBlocked(p, ack, draft) : 'Checking…'
  const f = p?.files[Math.min(fileSel, Math.max(0, (p?.files.length ?? 1) - 1))]

  if (result) {
    return (
      <Dialog open onOpenChange={(o) => !o && onClose()} wide title={`Roll back to version #${version.id}`} footer={<Button onClick={onClose}>Close</Button>}>
        {result.status === 'done' ? (
          <div className="space-y-3">
            <Callout tone="ok" title="Rolled back">
              {title}: now as in version #{version.id}
              {result.version_id ? `, recorded as version #${result.version_id}.` : '.'}
            </Callout>
            {result.notes.length > 0 && (
              <Callout tone="warn" title="To do">
                <List items={result.notes} />
              </Callout>
            )}
          </div>
        ) : result.site_tx ? (
          <SitePending id={result.site_tx.id} />
        ) : result.network_tx ? (
          <NetworkPending id={result.network_tx.id} />
        ) : null}
      </Dialog>
    )
  }

  return (
    <Dialog
      open
      onOpenChange={(o) => !o && onClose()}
      full
      title={`Roll back to version #${version.id}`}
      description={`${title} · ${fmtTime(version.created)}${version.actor_name ? ` · ${version.actor_name}` : ''}`}
      footer={
        <>
          {p && blocked && <span className="mr-auto text-[12.5px] text-fg-muted">{blocked}</span>}
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={!p || !!blocked || run.isPending} loading={run.isPending} onClick={() => p && run.mutate(p)}>
            <RotateCcw className="size-3.5" /> {p?.confirm ? 'Roll back (confirm afterwards)' : 'Roll back'}
          </Button>
        </>
      }
    >
      {preview.isLoading ? (
        <div className="flex items-center gap-2 p-6 text-[13px] text-fg-muted">
          <Spinner /> {kind === 'site' ? 'Reading the live files and checking each component with the restored configuration…' : 'Checking the version…'}
        </div>
      ) : preview.error ? (
        <ErrorBox error={preview.error} />
      ) : p ? (
        <div className="flex h-full min-h-0 flex-col gap-3 overflow-y-auto">
          {run.error && (
            <Callout tone="err" title="The rollback didn't start">
              {errorMessage(run.error)}{' '}
              <button className="text-accent hover:underline" onClick={() => void preview.refetch()}>
                Check again
              </button>
            </Callout>
          )}
          {p.unchanged && <Callout tone="info" title="Nothing to roll back">This version is what is in force.</Callout>}
          {p.blockers.length > 0 && (
            <Callout tone="err" title="The rollback can't run now">
              <List items={p.blockers} />
            </Callout>
          )}
          {p.problems.length > 0 && (
            <Callout tone="err" title="The version doesn't pass today's checks; nothing would be changed">
              <List items={p.problems} />
            </Callout>
          )}
          <div className="grid gap-3 lg:grid-cols-2">
            <div className="rounded-md border border-line px-3 py-2 text-[12.5px]">
              <p className="font-medium text-fg">What changes</p>
              {p.changes.length ? <List items={p.changes} className="mono text-[12px] text-fg-muted" /> : <p className="mt-1 text-fg-muted">No settings change.</p>}
            </div>
            <div className="space-y-3">
              {p.effects.length > 0 && (
                <Callout tone={p.confirm ? 'warn' : 'info'} title="What happens">
                  <List items={p.effects} />
                </Callout>
              )}
              {p.checks.length > 0 && (
                <div className="rounded-md border border-line px-3 py-2 text-[12.5px]">
                  <p className="font-medium text-fg">Configuration checks</p>
                  <ul className="mt-1 space-y-1">
                    {p.checks.map((c) => (
                      <li key={c.title} className="flex items-start gap-1.5">
                        {c.ok ? <CheckCircle2 className="mt-0.5 size-3.5 shrink-0 text-ok" /> : <XCircle className="mt-0.5 size-3.5 shrink-0 text-err" />}
                        <span>
                          {c.title} <span className="mono text-fg-subtle">{c.command}</span>
                          {!c.ok && c.output && <pre className="mono mt-1 max-h-32 overflow-auto whitespace-pre-wrap text-[11.5px] text-err">{c.output}</pre>}
                        </span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              {(p.secrets.length > 0 || p.missing_secrets.length > 0) && (
                <div className="flex items-start gap-2 rounded-md border border-line px-3 py-2 text-[12.5px] text-fg-muted">
                  <KeyRound className="mt-0.5 size-3.5 shrink-0" />
                  <span>
                    Secret values aren't versioned: the restored files use the values stored now
                    {kind === 'site' ? ' (or, for secrets since removed, the values saved with the version)' : ''}.
                    {p.missing_secrets.length > 0 && <span className="text-err"> No value exists for {p.missing_secrets.join(', ')}.</span>}
                  </span>
                </div>
              )}
            </div>
          </div>
          {p.warnings.length > 0 && (
            <div className="rounded-md border border-warn/30 bg-warn-soft px-3 py-2 text-[12.5px]">
              <div className="flex items-start gap-3">
                <ShieldAlert className="mt-0.5 size-4 shrink-0 text-warn" />
                <div className="flex-1 text-fg">
                  <List items={p.warnings} className="pl-4" />
                  <label className="mt-2 flex items-center gap-2 font-medium">
                    <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} /> I understand; roll back anyway
                  </label>
                </div>
              </div>
            </div>
          )}
          {p.draft_differs && (
            <div className="rounded-md border border-line px-3 py-2 text-[12.5px]">
              <p className="font-medium text-fg">The IMS setup draft holds settings that aren't deployed</p>
              <label className="mt-1.5 flex items-center gap-2">
                <input type="radio" name="draft" checked={draft === 'keep'} onChange={() => setDraft('keep')} /> Keep the draft as it is (deploy it later)
              </label>
              <label className="mt-1 flex items-center gap-2">
                <input type="radio" name="draft" checked={draft === 'replace'} onChange={() => setDraft('replace')} /> Replace the draft with the version's settings (the draft's changes are dropped)
              </label>
            </div>
          )}
          {p.files.length > 0 && (
            <div className="flex min-h-[320px] flex-1 overflow-hidden rounded-md border border-line">
              <SideNav count={p.files.length} className="border-r border-line">
                {p.files.map((x, i) => (
                  <button
                    key={x.path}
                    onClick={() => setFileSel(i)}
                    aria-current={i === fileSel ? 'true' : undefined}
                    className={cn('flex w-full items-center gap-2 border-b border-line/60 px-3 py-1.5 text-left', i === fileSel ? 'bg-surface-3' : 'hover:bg-surface-2')}
                    title={x.path}
                  >
                    <FileDiff className="size-3.5 shrink-0 text-fg-muted" />
                    <SideNavLabel name={x.path} className="mono text-[12px]" />
                    {x.status !== 'changed' && <Badge tone={x.status === 'removed' ? 'warn' : 'accent'} className="shrink-0">{x.status === 'removed' ? 'removed' : 're-created'}</Badge>}
                    {x.external && <Badge tone="warn" className="shrink-0">outside</Badge>}
                  </button>
                ))}
              </SideNav>
              <div className="flex min-w-0 flex-1 flex-col">
                {f && (
                  <>
                    <div className="flex items-center gap-2 border-b border-line px-3 py-1.5 text-[12px] text-fg-muted">
                      <span className="mono truncate" title={f.path}>
                        {f.path}
                      </span>
                      <span className="ml-auto shrink-0">live ← → version #{version.id}</span>
                    </div>
                    <div className="min-h-0 flex-1">
                      <DiffViewer original={f.before} modified={f.after} language={f.language} path={`/rollback${f.path}`} />
                    </div>
                  </>
                )}
              </div>
            </div>
          )}
          {!p.files.length && !p.unchanged && (
            <div className="min-h-[280px] flex-1 overflow-hidden rounded-md border border-line">
              <DiffViewer original={p.current} modified={p.target} language="json" path={`/rollback/${kind}/${version.id}.json`} />
            </div>
          )}
          <label className="block text-[12.5px]">
            <span className="text-fg-muted">Reason (recorded in the history and the audit log)</span>
            <Input value={reason} maxLength={300} onChange={(e) => setReason(e.target.value)} placeholder="Why roll back?" className="mt-1" />
          </label>
        </div>
      ) : null}
    </Dialog>
  )
}

/** Follows an IMS configuration rollback: deployment, then the countdown. */
function SitePending({ id }: { id: string }) {
  const qc = useQueryClient()
  const tx = useLiveQuery({
    topic: "status:bindings-tx",
    queryKey: ['bindings-tx'],
    queryFn: () => unwrap(api.GET('/ims/bindings/tx')),
    refetchInterval: 1000,
  }).data?.tx
  const now = useNow(tx?.status === 'pending')
  const job = useJob(tx?.id === id ? (tx.status === 'applying' ? tx.apply_job : tx.rollback_job) : undefined).data
  const done = () => void qc.invalidateQueries()
  const keep = useMutation({ mutationFn: () => unwrap(api.POST('/ims/bindings/tx/{id}/confirm', { params: { path: { id } } })), onSuccess: done })
  const revert = useMutation({ mutationFn: () => unwrap(api.POST('/ims/bindings/tx/{id}/revert', { params: { path: { id } } })), onSuccess: done })
  if (!tx || tx.id !== id) return <Spinner className="m-6" />
  const left = tx.deadline ? (new Date(tx.deadline).getTime() - now) / 1000 : 0
  return (
    <div className="space-y-3 text-[13px]">
      {tx.status === 'applying' && <Callout tone="info" title="Restoring the version…">The configuration in force was recorded first; a revert puts it back.</Callout>}
      {tx.status === 'pending' && (
        <Callout tone="warn" title={`Keep the rolled-back configuration? ${countdown(left)} left`}>
          Check calls and registrations now. Unless you keep it, the previous configuration is put back when the time runs out.
          <div className="mt-2 flex gap-2">
            <Button variant="primary" size="sm" disabled={keep.isPending || revert.isPending || left <= 0} onClick={() => keep.mutate()}>
              Keep it
            </Button>
            <Button variant="outline" size="sm" disabled={keep.isPending || revert.isPending} onClick={() => revert.mutate()}>
              Revert now
            </Button>
          </div>
        </Callout>
      )}
      {tx.status === 'committed' && <Callout tone="ok" title="Kept">The IMS configuration is as in the version; the rollback is recorded in the history.</Callout>}
      {(tx.status === 'rolling_back' || tx.status === 'rolled_back') && (
        <Callout tone="warn" title={tx.status === 'rolling_back' ? 'Putting the previous configuration back…' : 'The previous configuration is back'}>
          {tx.reason}
        </Callout>
      )}
      {(tx.status === 'failed' || tx.status === 'rollback_failed') && <Callout tone="err" title="The rollback did not finish">{tx.reason}</Callout>}
      {(keep.error || revert.error) && <ErrorBox error={keep.error ?? revert.error} />}
      {job && <JobSteps job={job} />}
      {job && (
        <Link to="/jobs/$id" params={{ id: String(job.id) }} className="text-[12.5px] text-accent hover:underline">
          Job log and file diffs
        </Link>
      )}
    </div>
  )
}

/** Follows a network rollback: the countdown to keep it. */
function NetworkPending({ id }: { id: string }) {
  const qc = useQueryClient()
  useEffect(() => {
    followed.add(id)
    notifyFollowers()
    return () => {
      followed.delete(id)
      notifyFollowers()
    }
  }, [id])
  const [outcome, setOutcome] = useState<'kept' | 'reverted'>()
  const net = useLiveQuery({ topic: "status:network", queryKey: ['network'], queryFn: () => unwrap(api.GET('/network')), refetchInterval: 2000 })
  const pending = net.data?.pending?.id === id ? net.data.pending : undefined
  const now = useNow(!!pending)
  const done = () => void qc.invalidateQueries()
  const keep = useMutation({
    mutationFn: () => unwrap(api.POST('/network/transactions/{id}/confirm', { params: { path: { id } } })),
    onSuccess: () => {
      setOutcome('kept')
      done()
    },
  })
  const revert = useMutation({
    mutationFn: () => unwrap(api.POST('/network/transactions/{id}/revert', { params: { path: { id } } })),
    onSuccess: () => {
      setOutcome('reverted')
      done()
    },
  })
  if (outcome === 'kept') return <Callout tone="ok" title="Kept">The network is as in the version; the rollback is recorded in the history.</Callout>
  if (outcome === 'reverted') return <Callout tone="warn" title="Reverted">The previous network configuration is back.</Callout>
  if (net.isLoading) return <Spinner className="m-6" />
  if (!pending) {
    return (
      <Callout tone="warn" title="The change is no longer waiting for confirmation">
        It was confirmed or reverted elsewhere, or its time ran out; see the Network page.
      </Callout>
    )
  }
  const left = (new Date(pending.deadline).getTime() - now) / 1000
  return (
    <div className="space-y-3 text-[13px]">
      <Callout tone="warn" title={`Keep the rolled-back network? ${countdown(left)} left`}>
        If this page stops responding, the change is reverted automatically when the time runs out.
        <div className="mt-2 flex gap-2">
          <Button variant="primary" size="sm" disabled={keep.isPending || revert.isPending || left <= 0} onClick={() => keep.mutate()}>
            Keep it
          </Button>
          <Button variant="outline" size="sm" disabled={keep.isPending || revert.isPending} onClick={() => revert.mutate()}>
            Revert now
          </Button>
        </div>
      </Callout>
      {(keep.error || revert.error) && <ErrorBox error={keep.error ?? revert.error} />}
    </div>
  )
}

function useNow(ticking: boolean) {
  const [now, setNow] = useState(Date.now())
  useEffect(() => {
    if (!ticking) return
    const t = setInterval(() => setNow(Date.now()), 500)
    return () => clearInterval(t)
  }, [ticking])
  return now
}
