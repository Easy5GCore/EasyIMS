import { useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { toast } from 'sonner'
import { FileCode2, FilePen, History, Layers, Lock, RotateCcw } from 'lucide-react'
import { api, errorMessage, unwrap, type Schemas } from '@/lib/api'
import { useCan } from '@/lib/auth'
import { cn, fmtRelative, fmtTime } from '@/lib/utils'
import { currentRevisionId, fileSummary, revisionSource, versionSource } from '@/lib/history'
import { Badge, Button, Dialog, Empty, Segmented, Spinner } from '@/components/ui'
import { DiffViewer } from '@/components/monaco/editors'
import { SideNav } from '@/components/layout/SidePanel'
import { jobStatusLabel, jobTone } from './JobProgress'
import { RollbackDialog, type RollbackTarget } from './RollbackDialog'

type Version = Schemas['ComponentVersion']
export type HistoryTab = 'versions' | 'file'

function useRevision(id?: number) {
  return useQuery({
    queryKey: ['revision', id],
    queryFn: () => unwrap(api.GET('/config/revisions/{id}', { params: { path: { id: id! } } })),
    enabled: !!id,
    staleTime: Infinity, // revisions never change
  })
}

/** What one version changed in one file: its previous revision → this one. */
function VersionFileDiff({ file }: { file: Version['files'][number] }) {
  const cur = useRevision(file.revision_id)
  const prev = useRevision(file.prev_revision_id || undefined)
  if (cur.isLoading || prev.isLoading) {
    return (
      <div className="grid h-full place-items-center">
        <Spinner />
      </div>
    )
  }
  if (!cur.data) return null
  return (
    <div className="flex h-full flex-col">
      <p className="border-b border-line px-3 py-1.5 text-[12px] text-fg-muted">
        <span className="mono">{file.path}</span> ·{' '}
        {file.prev_revision_id ? `revision #${file.prev_revision_id} ← → #${file.revision_id}` : `first record (#${file.revision_id})`}
        {file.deleted && <span className="text-warn"> · the file was removed in this version</span>}
      </p>
      <div className="min-h-0 flex-1">
        <DiffViewer original={prev.data?.content ?? ''} modified={cur.data.content} language={file.language} path={`/version${file.revision_id}${file.path}`} />
      </div>
    </div>
  )
}

function VersionsTab({
  component,
  canWrite,
  drift,
  onRollback,
}: {
  component: string
  canWrite: boolean
  drift: boolean
  onRollback: (v: Version) => void
}) {
  const list = useQuery({
    queryKey: ['versions', component],
    queryFn: () => unwrap(api.GET('/config/components/{component}/versions', { params: { path: { component }, query: { limit: 200 } } })),
  })
  const [sel, setSel] = useState<number>()
  const [fileSel, setFileSel] = useState(0)
  const versions = list.data ?? []
  const v = versions.find((x) => x.id === sel) ?? versions[0]
  useEffect(() => setFileSel(0), [v?.id])

  if (list.isLoading) return <Spinner className="m-6" />
  if (!versions.length) {
    return (
      <Empty icon={<History className="size-6" />} title="No versions yet">
        EasyIMS records a version when it first sees the files and after every apply, deployment, rollback or outside change.
      </Empty>
    )
  }
  const src = v ? versionSource(v.source) : undefined
  // Rolling back to the newest version only does something if a file has
  // changed on disk since.
  const canRoll = canWrite && v && (!v.current || drift)
  const f = v?.files[Math.min(fileSel, v.files.length - 1)]
  return (
    <div className="flex h-full min-h-0 overflow-hidden rounded-md border border-line">
      <SideNav title="Versions" label="version list" count={versions.length} auto={false} defaultWidth={320} min={248} className="border-r border-line">
        {versions.map((x) => {
          const s = versionSource(x.source)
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
                {x.job_status && x.job_status !== 'succeeded' && <Badge tone={jobTone(x.job_status)}>{jobStatusLabel[x.job_status] ?? x.job_status}</Badge>}
                <span className="ml-auto shrink-0 text-[11.5px] text-fg-subtle" title={fmtTime(x.created_at)}>
                  {fmtRelative(x.created_at)}
                </span>
              </div>
              <p className="mt-0.5 truncate text-[12px] text-fg-muted">{[x.author_name, x.reason].filter(Boolean).join(' · ') || '—'}</p>
              <p className="mono mt-0.5 truncate text-[11.5px] text-fg-subtle">
                {x.files.length} file{x.files.length === 1 ? '' : 's'}: {fileSummary(x.files.map((y) => y.rel))}
              </p>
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
                {fmtTime(v.created_at)} ({fmtRelative(v.created_at)}){v.author_name ? ` · ${v.author_name}` : ''}
                {v.job_id ? (
                  <>
                    {' · '}
                    <Link to="/jobs/$id" params={{ id: String(v.job_id) }} className="text-accent hover:underline">
                      job #{v.job_id}
                    </Link>
                  </>
                ) : null}
              </p>
              {v.reason && <p className="mt-0.5 text-[12.5px] text-fg">{v.reason}</p>}
            </div>
            {canRoll && (
              <Button variant="primary" size="sm" onClick={() => onRollback(v)}>
                <RotateCcw className="size-3.5" /> Roll back the component to this version
              </Button>
            )}
          </div>
          <div className="flex flex-wrap gap-1.5 border-b border-line px-4 py-2">
            {v.files.map((x, i) => (
              <button
                key={x.path}
                onClick={() => setFileSel(i)}
                className={cn('mono flex items-center gap-1.5 rounded px-2 py-1 text-[12px]', i === fileSel ? 'bg-surface-3 text-fg' : 'text-fg-muted hover:bg-surface-2')}
                title={x.path}
              >
                <FileCode2 className="size-3.5" /> {x.rel}
                {x.deleted && <Badge tone="warn">removed</Badge>}
              </button>
            ))}
          </div>
          <div className="min-h-0 flex-1">{f && <VersionFileDiff key={f.revision_id} file={f} />}</div>
        </div>
      )}
    </div>
  )
}

function FileTab({
  component,
  path,
  live,
  language,
  canWrite,
  drift,
  onRollback,
  onLoaded,
}: {
  component: string
  path: string
  live: string
  language: string
  canWrite: boolean
  drift: boolean
  onRollback: (r: Schemas['RevisionMeta']) => void
  onLoaded: () => void
}) {
  const qc = useQueryClient()
  const [sel, setSel] = useState<number>()
  const list = useQuery({
    queryKey: ['revisions', component, path],
    queryFn: () => unwrap(api.GET('/config/components/{component}/revisions', { params: { path: { component }, query: { path, limit: 200 } } })),
  })
  const revs = useMemo(() => list.data ?? [], [list.data])
  const current = currentRevisionId(revs)
  useEffect(() => {
    if (revs.length && !sel) setSel(revs[0].id)
  }, [revs, sel])
  const rev = useRevision(sel)
  const meta = revs.find((r) => r.id === sel)
  const restore = useMutation({
    mutationFn: (id: number) => unwrap(api.POST('/config/revisions/{id}/restore', { params: { path: { id } } })),
    onSuccess: () => {
      toast.success('Revision loaded into the draft. Review and apply it to make it live.')
      qc.invalidateQueries({ queryKey: ['file', component] })
      qc.invalidateQueries({ queryKey: ['component', component] })
      qc.invalidateQueries({ queryKey: ['components'] })
      onLoaded()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  const rollable = (r: Schemas['RevisionMeta']) => canWrite && r.restorable && (r.id !== current || drift)

  if (list.isLoading) return <Spinner className="m-6" />
  return (
    <div className="flex h-full min-h-0 overflow-hidden rounded-md border border-line">
      <SideNav title="Revisions" label="revision list" count={revs.length} auto={false} defaultWidth={320} min={248} className="border-r border-line">
        {revs.map((r) => {
          const s = revisionSource(r.source, component, r.restorable)
          return (
            <div key={r.id} className={cn('group flex border-b border-line/60', sel === r.id ? 'bg-surface-3' : 'hover:bg-surface-2')}>
              <button onClick={() => setSel(r.id)} aria-current={sel === r.id ? 'true' : undefined} className="min-w-0 flex-1 px-3 py-2 text-left">
                <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <span className="mono text-[12px] text-fg">#{r.id}</span>
                  <Badge tone={s.tone}>{s.label}</Badge>
                  {r.deleted && <Badge tone="warn">removed</Badge>}
                  {r.id === current && <Badge tone="ok">live</Badge>}
                  <span className="ml-auto shrink-0 text-[11.5px] text-fg-subtle" title={fmtTime(r.created_at)}>
                    {fmtRelative(r.created_at)}
                  </span>
                </div>
                <p className="mt-0.5 truncate text-[12px] text-fg-muted">{[r.author_name, r.reason].filter(Boolean).join(' · ') || '—'}</p>
              </button>
              {rollable(r) && (
                <button
                  onClick={() => onRollback(r)}
                  className="shrink-0 px-2 text-fg-subtle hover:text-accent"
                  title={`Roll back to revision #${r.id}`}
                  aria-label={`Roll back to revision #${r.id}`}
                >
                  <RotateCcw className="size-3.5" />
                </button>
              )}
            </div>
          )
        })}
      </SideNav>
      <div className="flex min-w-0 flex-1 flex-col">
        {rev.data && meta ? (
          <>
            <div className="flex flex-wrap items-center gap-2 border-b border-line px-3 py-1.5 text-[12px] text-fg-muted">
              <span>revision #{rev.data.id} ← → live</span>
              {!meta.restorable && <span className="text-fg-subtle">· an IMS rendering merged with your edits before it was written; not a state the file had</span>}
              {meta.deleted && <span className="text-warn">· the file was removed; rolling back to this removes it again</span>}
              {canWrite && (
                <div className="ml-auto flex items-center gap-1.5">
                  <Button variant="ghost" size="sm" loading={restore.isPending} disabled={meta.deleted} onClick={() => restore.mutate(rev.data.id)} title="Load this revision into the draft to edit it before applying">
                    <FilePen className="size-3.5" /> Open in draft
                  </Button>
                  <Button variant="primary" size="sm" disabled={!rollable(meta)} onClick={() => onRollback(meta)} title={rollable(meta) ? undefined : meta.restorable ? 'This is the live version' : 'Not a state the file had'}>
                    <RotateCcw className="size-3.5" /> Roll back to this version
                  </Button>
                </div>
              )}
            </div>
            <div className="min-h-0 flex-1">
              <DiffViewer original={rev.data.content} modified={live} language={language} path={`/rev${rev.data.id}${path}`} />
            </div>
          </>
        ) : (
          <div className="grid h-full place-items-center">{sel ? <Spinner /> : <History className="size-5 text-fg-subtle" />}</div>
        )}
      </div>
    </div>
  )
}

/**
 * The history of a component (its versions) and of one of its files (the
 * file's revisions), with one-click rollback of either. Read-only without
 * config.write.
 */
export function HistoryDialog({
  component,
  title,
  open,
  onOpenChange,
  tab,
  onTabChange,
  file,
  canWrite,
  drift,
}: {
  component: string
  title: string
  open: boolean
  onOpenChange: (v: boolean) => void
  tab: HistoryTab
  onTabChange: (t: HistoryTab) => void
  file?: { path: string; rel: string; live: string; language: string; drift: boolean }
  canWrite: boolean
  /** some file of the component changed on disk and isn't recorded yet */
  drift: boolean
}) {
  const [target, setTarget] = useState<{ target: RollbackTarget; label: string }>()
  return (
    <>
      <Dialog
        open={open && !target}
        onOpenChange={onOpenChange}
        full
        title={`History · ${title}`}
        description="Every apply, deployment, rollback and change made outside EasyIMS is kept. Rolling back validates and applies that version as a new one; nothing is rewritten."
        footer={
          <>
            {!canWrite && (
              <span className="mr-auto flex items-center gap-1.5 text-[12.5px] text-fg-muted">
                <Lock className="size-3.5" /> Read-only: rolling back needs the config.write permission.
              </span>
            )}
            <Button variant="ghost" onClick={() => onOpenChange(false)}>
              Close
            </Button>
          </>
        }
      >
        <div className="flex h-full min-h-0 flex-col gap-3">
          <Segmented<HistoryTab>
            value={tab}
            onChange={onTabChange}
            options={[
              { value: 'versions', label: <><Layers className="size-3.5" /> Component versions</> },
              { value: 'file', label: <><FileCode2 className="size-3.5" /> {file ? file.rel : 'File'}</>, disabled: !file, title: file ? file.path : 'Select a file first' },
            ]}
          />
          <div className="min-h-0 flex-1">
            {tab === 'versions' || !file ? (
              <VersionsTab
                component={component}
                canWrite={canWrite}
                drift={drift}
                onRollback={(v) => setTarget({ target: { version: v.id }, label: `version #${v.id}` })}
              />
            ) : (
              <FileTab
                key={file.path}
                component={component}
                path={file.path}
                live={file.live}
                language={file.language}
                canWrite={canWrite}
                drift={file.drift}
                onRollback={(r) => setTarget({ target: { revision: r.id }, label: `revision #${r.id} of ${file.rel}` })}
                onLoaded={() => onOpenChange(false)}
              />
            )}
          </div>
        </div>
      </Dialog>
      {target && (
        <RollbackDialog
          component={component}
          title={title}
          target={target.target}
          label={target.label}
          open
          onOpenChange={(o) => {
            if (!o) setTarget(undefined)
          }}
        />
      )}
    </>
  )
}

/**
 * A History button for a page whose settings are a configuration component
 * (such as the host time): its versions, with rollback.
 */
export function ComponentHistoryButton({ component, title }: { component: string; title: string }) {
  const can = useCan()
  const [open, setOpen] = useState(false)
  const [tab, setTab] = useState<HistoryTab>('versions')
  return (
    <>
      <Button variant="outline" size="sm" onClick={() => setOpen(true)} title="Earlier versions of these files, with one-click rollback">
        <History className="size-3.5" /> History
      </Button>
      {open && <HistoryDialog component={component} title={title} open onOpenChange={setOpen} tab={tab} onTabChange={setTab} canWrite={can('config.write')} drift={false} />}
    </>
  )
}
