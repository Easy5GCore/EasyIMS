import { useCallback, useEffect, useMemo, useState } from 'react'
import { useParams } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import {
  AlertTriangle,
  Code2,
  FileCode2,
  FileText,
  FolderOpen,
  History,
  RotateCcw,
  Save,
  SlidersHorizontal,
  Trash2,
  Undo2,
} from 'lucide-react'
import { api, errorMessage, unwrap, type ManagedFile } from '@/lib/api'
import { useCan } from '@/lib/auth'
import { socket } from '@/lib/ws'
import { cn, fmtRelative } from '@/lib/utils'
import { Badge, Button, Confirm, Dialog, Dot, Empty, ErrorBox, Segmented, Spinner, Tip } from '@/components/ui'
import { CodeEditor, DiffViewer } from '@/components/monaco/editors'
import { SettingsView, type SettingChange } from '@/components/config/SettingsView'
import { ReviewDialog } from '@/components/config/ReviewDialog'
import { serviceLabel, serviceTone, useServices } from './services'

type Mode = 'settings' | 'advanced'

const sourceTone: Record<string, 'accent' | 'warn' | 'neutral' | 'info'> = { easyims: 'accent', external: 'warn', initial: 'neutral', restore: 'info', upgrade: 'info', base: 'neutral' }
const sourceLabel: Record<string, string> = { easyims: 'EasyIMS', external: 'outside EasyIMS', initial: 'first seen', restore: 'restored', upgrade: 'upgrade', base: 'package default' }

function FileTree({ files, selected, onSelect }: { files: ManagedFile[]; selected?: string; onSelect: (p: string) => void }) {
  const groups = useMemo(() => {
    const m = new Map<string, ManagedFile[]>()
    for (const f of files) {
      const i = f.rel.lastIndexOf('/')
      const dir = f.rel.startsWith('/') ? f.rel.slice(0, i) || '/' : i >= 0 ? f.rel.slice(0, i) : ''
      m.set(dir, [...(m.get(dir) ?? []), f])
    }
    return [...m.entries()].sort((a, b) => a[0].localeCompare(b[0]))
  }, [files])
  return (
    <div className="py-1.5">
      {groups.map(([dir, list]) => (
        <div key={dir || '.'} className="mb-1">
          {dir && (
            <p className="mono flex items-center gap-1.5 px-3 pb-0.5 pt-2 text-[11px] text-fg-subtle">
              <FolderOpen className="size-3" />
              {dir}
            </p>
          )}
          {list.map((f) => {
            const name = f.rel.slice(f.rel.lastIndexOf('/') + 1)
            return (
              <button
                key={f.path}
                onClick={() => onSelect(f.path)}
                className={cn(
                  'flex w-full items-center gap-2 px-3 py-1 text-left text-[12.5px]',
                  dir && 'pl-6',
                  selected === f.path ? 'bg-surface-3 text-fg' : 'text-fg-muted hover:bg-surface-2 hover:text-fg',
                )}
                title={f.path}
              >
                {f.format ? <FileCode2 className={cn('size-3.5 shrink-0', selected === f.path ? 'text-accent' : 'text-fg-subtle')} /> : <FileText className="size-3.5 shrink-0 text-fg-subtle" />}
                <span className="mono min-w-0 flex-1 truncate">{name}</span>
                {f.drift && (
                  <Tip content="Changed outside EasyIMS; not yet recorded">
                    <AlertTriangle className="size-3 text-warn" />
                  </Tip>
                )}
                {f.in_draft && (
                  <Tip content="Has unapplied changes">
                    <span className="size-1.5 rounded-full bg-warn" />
                  </Tip>
                )}
              </button>
            )
          })}
        </div>
      ))}
    </div>
  )
}

function RevisionsDialog({ component, path, open, onOpenChange, live, language }: { component: string; path: string; open: boolean; onOpenChange: (v: boolean) => void; live: string; language: string }) {
  const qc = useQueryClient()
  const [sel, setSel] = useState<number>()
  const list = useQuery({
    queryKey: ['revisions', component, path],
    queryFn: () => unwrap(api.GET('/config/components/{component}/revisions', { params: { path: { component }, query: { path, limit: 200 } } })),
    enabled: open,
  })
  const rev = useQuery({
    queryKey: ['revision', sel],
    queryFn: () => unwrap(api.GET('/config/revisions/{id}', { params: { path: { id: sel! } } })),
    enabled: !!sel,
  })
  useEffect(() => {
    if (open && list.data?.length && !sel) setSel(list.data[0].id)
  }, [open, list.data, sel])
  const restore = useMutation({
    mutationFn: (id: number) => unwrap(api.POST('/config/revisions/{id}/restore', { params: { path: { id } } })),
    onSuccess: () => {
      toast.success('Revision loaded into the draft. Review and apply it to make it live.')
      qc.invalidateQueries({ queryKey: ['file', component] })
      qc.invalidateQueries({ queryKey: ['components'] })
      onOpenChange(false)
    },
    onError: (e) => toast.error(errorMessage(e)),
  })
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      full
      title="Revision history"
      description={<span className="mono">{path}</span>}
      footer={
        <Button variant="primary" disabled={!sel} loading={restore.isPending} onClick={() => sel && restore.mutate(sel)}>
          <RotateCcw className="size-3.5" /> Load this revision into the draft
        </Button>
      }
    >
      <div className="flex h-full min-h-0 overflow-hidden rounded-md border border-line">
        <div className="w-72 shrink-0 overflow-y-auto border-r border-line">
          {list.isLoading && <Spinner className="m-4" />}
          {list.data?.map((r) => (
            <button key={r.id} onClick={() => setSel(r.id)} className={cn('block w-full border-b border-line/60 px-3 py-2 text-left', sel === r.id ? 'bg-surface-3' : 'hover:bg-surface-2')}>
              <div className="flex items-center gap-2">
                <span className="mono text-[12px] text-fg">#{r.id}</span>
                <Badge tone={sourceTone[r.source] ?? 'neutral'}>{sourceLabel[r.source] ?? r.source}</Badge>
                <span className="ml-auto text-[11.5px] text-fg-subtle">{fmtRelative(r.created_at)}</span>
              </div>
              <p className="mt-0.5 truncate text-[12px] text-fg-muted">{[r.author_name, r.reason].filter(Boolean).join(' · ') || '—'}</p>
            </button>
          ))}
        </div>
        <div className="min-w-0 flex-1">
          {rev.data ? (
            <div className="flex h-full flex-col">
              <p className="border-b border-line px-3 py-1.5 text-[12px] text-fg-muted">revision #{rev.data.id} ← → live</p>
              <div className="min-h-0 flex-1">
                <DiffViewer original={rev.data.content} modified={live} language={language} path={`/rev${rev.data.id}${path}`} />
              </div>
            </div>
          ) : (
            <div className="grid h-full place-items-center">{sel ? <Spinner /> : <History className="size-5 text-fg-subtle" />}</div>
          )}
        </div>
      </div>
    </Dialog>
  )
}

export function ComponentPage() {
  const { component } = useParams({ strict: false }) as { component: string }
  const can = useCan()
  const qc = useQueryClient()
  const canWrite = can('config.write')
  const canAdvanced = can('config.advanced')

  const comp = useQuery({
    queryKey: ['component', component],
    queryFn: () => unwrap(api.GET('/config/components/{component}', { params: { path: { component } } })),
  })
  const services = useServices()
  const [selected, setSelected] = useState<string>()
  const [mode, setMode] = useState<Mode>('settings')
  const [buffer, setBuffer] = useState<string>()
  const [jumpLine, setJumpLine] = useState<number>()
  const [reviewOpen, setReviewOpen] = useState(false)
  const [historyOpen, setHistoryOpen] = useState(false)
  const [discardOpen, setDiscardOpen] = useState(false)

  const files = comp.data?.files ?? []
  useEffect(() => {
    if (!files.length) return
    if (!selected || !files.some((f) => f.path === selected)) {
      const entry = files.find((f) => comp.data?.entry && f.rel === comp.data.entry) ?? files.find((f) => f.format) ?? files[0]
      setSelected(entry.path)
    }
  }, [files, selected, comp.data?.entry])

  const [allModules, setAllModules] = useState(false)
  const file = useQuery({
    queryKey: ['file', component, selected, allModules],
    queryFn: () =>
      unwrap(api.GET('/config/components/{component}/file', { params: { path: { component }, query: { path: selected!, all_modules: allModules || undefined } } })),
    enabled: !!selected,
    // Keep showing the file while the "all modules" view loads.
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[2] === selected ? prev : undefined),
  })
  // The settings catalog of the file's project: static per EasyIMS build.
  const project = file.data?.catalog?.project as 'kamailio' | 'pyhss' | 'rtpengine' | 'redis' | 'mariadb' | undefined
  const docs = useQuery({
    queryKey: ['catalog-docs', project, component],
    queryFn: () => unwrap(api.GET('/config/catalog/{project}', { params: { path: { project: project! }, query: { component } } })),
    enabled: !!project,
    staleTime: Infinity,
    gcTime: Infinity,
  })
  const docsMap = useMemo(() => (docs.data ? new Map(docs.data.entries.map((e) => [e.key, e])) : undefined), [docs.data])
  const effective = file.data ? (file.data.draft ?? file.data.live) : ''
  const dirty = buffer !== undefined && buffer !== effective

  useEffect(() => {
    setBuffer(undefined)
  }, [selected, file.data?.draft, file.data?.live_sha])

  useEffect(() => {
    if (file.data && !file.data.format) setMode('advanced')
  }, [file.data])

  useEffect(() => {
    return socket.subscribe(`config:${component}`, (e) => {
      qc.invalidateQueries({ queryKey: ['component', component] })
      qc.invalidateQueries({ queryKey: ['components'] })
      if (e.type === 'external_change') {
        const d = e.data as { path?: string }
        toast.warning('A managed file changed outside EasyIMS', { description: d.path })
        qc.invalidateQueries({ queryKey: ['file', component] })
      }
    })
  }, [component, qc])

  const refresh = useCallback(() => {
    qc.invalidateQueries({ queryKey: ['file', component, selected] })
    qc.invalidateQueries({ queryKey: ['component', component] })
    qc.invalidateQueries({ queryKey: ['components'] })
  }, [qc, component, selected])

  const changeSetting = useMutation({
    mutationFn: (c: SettingChange) =>
      unwrap(
        api.POST('/config/components/{component}/draft/settings', {
          params: { path: { component }, query: { path: selected!, all_modules: allModules || undefined } },
          body: { changes: [c] },
        }),
      ),
    onSuccess: (fc, c) => {
      qc.setQueryData(['file', component, selected, allModules], fc)
      const name = c.name || c.key.slice(c.key.indexOf(':') + 1).replace(/#\d+$/, '')
      if (c.secret) {
        toast.success(`Secret ${name} stored`, { description: 'The draft holds only a placeholder; the value is written when you apply.' })
        qc.invalidateQueries({ queryKey: ['secrets'] })
      } else if (c.create) toast.success(`Added ${name} to the draft`)
      qc.invalidateQueries({ queryKey: ['component', component] })
      qc.invalidateQueries({ queryKey: ['components'] })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  const saveDraft = useMutation({
    mutationFn: (content: string) => unwrap(api.PUT('/config/components/{component}/draft/file', { params: { path: { component }, query: { path: selected! } }, body: { content } })),
    onSuccess: () => {
      toast.success('Saved to draft')
      refresh()
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  const discard = useMutation({
    mutationFn: (path?: string) => unwrap(api.DELETE('/config/components/{component}/draft', { params: { path: { component }, query: { path } } })),
    onSuccess: () => {
      toast.success('Draft discarded')
      setDiscardOpen(false)
      refresh()
      qc.invalidateQueries({ queryKey: ['file', component] })
    },
    onError: (e) => toast.error(errorMessage(e)),
  })

  const switchMode = async (m: Mode) => {
    if (m === mode) return
    if (mode === 'advanced' && dirty && buffer !== undefined) {
      await saveDraft.mutateAsync(buffer)
    }
    setMode(m)
  }

  const jumpTo = (line: number) => {
    setMode('advanced')
    setJumpLine(undefined)
    requestAnimationFrame(() => setJumpLine(line))
  }

  const jumpToFile = (p: string, line: number) => {
    const root = comp.data?.root
    const abs = p.startsWith('/') ? p : root ? `${root}/${p}` : p
    const match = files.find((f) => f.path === abs || f.path.endsWith('/' + p))
    if (match) {
      setReviewOpen(false)
      setSelected(match.path)
      jumpTo(line)
    }
  }

  const draftFiles = files.filter((f) => f.in_draft).length
  const units = (services.data ?? []).filter((s) => comp.data?.units?.includes(s.name))

  if (comp.isLoading) {
    return (
      <div className="grid h-64 place-items-center">
        <Spinner />
      </div>
    )
  }
  if (comp.error) return <ErrorBox error={comp.error} className="m-6" />
  const c = comp.data!

  return (
    <div className="flex h-full flex-col">
      {/* Header */}
      <div className="flex flex-wrap items-center gap-x-6 gap-y-2 border-b border-line bg-surface/50 px-5 py-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <h1 className="text-[17px] font-semibold tracking-tight">{c.title}</h1>
            <Badge>{c.group}</Badge>
            {c.busy && <Badge tone="info">applying…</Badge>}
          </div>
          <p className="mono mt-0.5 text-[12px] text-fg-subtle">{c.root || c.files?.map((f) => f.path).join(', ')}</p>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          {units.map((u) => (
            <span key={u.name} className="flex items-center gap-1.5 text-[12px] text-fg-muted">
              <Dot tone={serviceTone(u)} />
              <span className="mono">{u.name.replace('.service', '')}</span>
              <span className="text-fg-subtle">{serviceLabel(u)}</span>
            </span>
          ))}
        </div>
        <div className="ml-auto flex items-center gap-2">
          {draftFiles > 0 && canWrite && (
            <Button variant="ghost" size="sm" onClick={() => setDiscardOpen(true)}>
              <Trash2 className="size-3.5" /> Discard draft
            </Button>
          )}
          <Button variant="primary" disabled={!draftFiles || !canWrite || c.busy} onClick={() => setReviewOpen(true)}>
            Review & apply{draftFiles ? ` · ${draftFiles} file${draftFiles > 1 ? 's' : ''}` : ''}
          </Button>
        </div>
      </div>

      {c.error && <ErrorBox error={c.error} className="mx-5 mt-3" />}

      {files.length === 0 ? (
        <Empty icon={<FolderOpen className="size-6" />} title="No configuration files found">
          {c.title} isn't installed or provisioned on this host yet. Run its setup wizard first.
        </Empty>
      ) : (
        <div className="flex min-h-0 flex-1">
          <aside className="w-64 shrink-0 overflow-y-auto border-r border-line bg-surface/40">
            <FileTree files={files} selected={selected} onSelect={setSelected} />
          </aside>
          <section className="flex min-w-0 flex-1 flex-col">
            {/* File toolbar */}
            <div className="flex flex-wrap items-center gap-3 border-b border-line px-4 py-2">
              <Segmented<Mode>
                value={mode}
                onChange={switchMode}
                options={[
                  { value: 'settings', label: <><SlidersHorizontal className="size-3.5" /> Settings</>, disabled: !file.data?.format, title: file.data?.format ? undefined : 'No settings view for this file type' },
                  { value: 'advanced', label: <><Code2 className="size-3.5" /> Advanced</> },
                ]}
              />
              <span className="mono truncate text-[12px] text-fg-muted">{selected}</span>
              {file.data?.in_draft && <Badge tone="warn">draft</Badge>}
              {mode === 'advanced' && !canAdvanced && <Badge>read-only</Badge>}
              <div className="ml-auto flex items-center gap-1.5">
                {mode === 'advanced' && canAdvanced && (
                  <>
                    {dirty && (
                      <Button variant="ghost" size="sm" onClick={() => setBuffer(undefined)}>
                        <Undo2 className="size-3.5" /> Revert edits
                      </Button>
                    )}
                    <Button variant={dirty ? 'primary' : 'secondary'} size="sm" disabled={!dirty} loading={saveDraft.isPending} onClick={() => buffer !== undefined && saveDraft.mutate(buffer)}>
                      <Save className="size-3.5" /> Save to draft
                    </Button>
                  </>
                )}
                {file.data?.in_draft && canWrite && (
                  <Button variant="ghost" size="sm" onClick={() => discard.mutate(selected)} title="Discard this file's draft">
                    <Trash2 className="size-3.5" />
                  </Button>
                )}
                <Button variant="ghost" size="sm" onClick={() => setHistoryOpen(true)}>
                  <History className="size-3.5" /> History
                </Button>
              </div>
            </div>
            {file.data?.drift && (
              <div className="flex items-center gap-2 border-b border-warn/30 bg-warn-soft px-4 py-1.5 text-[12.5px] text-warn">
                <AlertTriangle className="size-3.5" /> This file was changed outside EasyIMS. The change is being recorded as a revision; EasyIMS never reverts it automatically.
              </div>
            )}
            <div className="min-h-0 flex-1">
              {file.isLoading ? (
                <div className="grid h-full place-items-center">
                  <Spinner />
                </div>
              ) : file.error ? (
                <ErrorBox error={file.error} className="m-4" />
              ) : file.data ? (
                mode === 'settings' && file.data.format ? (
                  <SettingsView
                    key={selected}
                    settings={file.data.settings ?? []}
                    format={file.data.format}
                    catalog={file.data.catalog}
                    docs={docsMap}
                    docsTitle={docs.data ? `${docs.data.title}` : undefined}
                    docsSources={docs.data?.sources}
                    docsLoading={docs.isLoading}
                    allModules={allModules}
                    onAllModulesChange={setAllModules}
                    canEdit={canWrite && !c.busy && !changeSetting.isPending}
                    canSecrets={canAdvanced}
                    onChange={(ch) => changeSetting.mutate(ch)}
                    onJumpToLine={jumpTo}
                    onOpenFile={setSelected}
                    parseError={file.data.parse_error}
                  />
                ) : (
                  <CodeEditor
                    key={selected}
                    path={`inmemory://edit${selected}`}
                    value={buffer ?? effective}
                    language={file.data.language}
                    readOnly={!canAdvanced || c.busy}
                    onChange={setBuffer}
                    revealLine={jumpLine}
                    onSave={() => buffer !== undefined && dirty && saveDraft.mutate(buffer)}
                  />
                )
              ) : null}
            </div>
          </section>
        </div>
      )}

      {reviewOpen && <ReviewDialog component={c} open={reviewOpen} onOpenChange={setReviewOpen} onJump={jumpToFile} />}
      {historyOpen && selected && <RevisionsDialog component={component} path={selected} open={historyOpen} onOpenChange={setHistoryOpen} live={file.data?.live ?? ''} language={file.data?.language ?? 'plaintext'} />}
      <Confirm open={discardOpen} onOpenChange={setDiscardOpen} title="Discard the whole draft?" danger confirmLabel="Discard" loading={discard.isPending} onConfirm={() => discard.mutate(undefined)}>
        Unapplied changes to {draftFiles} file{draftFiles === 1 ? '' : 's'} of {c.title} will be lost. The live configuration isn't affected.
      </Confirm>
    </div>
  )
}
