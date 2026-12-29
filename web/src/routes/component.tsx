import { SectionLayout } from "@/components/layout/SectionLayout";
import type { SectionItem } from "@/lib/sectionnav";
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate, useParams } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import {
  AlertTriangle,
  FileCode2,
  FileText,
  FolderOpen,
  History,
  Info,
  Save,
  Trash2,
  Undo2,
  Workflow,
} from 'lucide-react'
import { api, errorMessage, unwrap, type ManagedFile } from '@/lib/api'
import { useCan } from '@/lib/auth'
import { socket } from '@/lib/ws'
import { cn } from '@/lib/utils'
import { Badge, Button, Confirm, Dot, Empty, ErrorBox, PageActionBar, Spinner, Tip } from '@/components/ui'
import { CodeEditor } from '@/components/monaco/editors'
import { SideNav, SideNavLabel } from '@/components/layout/SidePanel'
import { ComponentDocs } from '@/components/config/ComponentDocs'
import { SettingsView, type SettingChange } from '@/components/config/SettingsView'
import { ReviewDialog } from '@/components/config/ReviewDialog'
import { HistoryDialog, type HistoryTab } from '@/components/config/HistoryDialog'
import { REBASED_NOTE } from '@/lib/stalefile'
import { FlowView, flowCapable, hasRoutes, isCscf, preferFlow } from '@/components/flow/lazy'
import { tabbedPageOf } from '@/lib/componentNav'
import { DNSBanner } from '@/components/dns/shared'
import { serviceLabel, serviceTone, useServices } from './services'

type Mode = 'settings' | 'advanced' | 'flow'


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
              <FolderOpen className="size-3 shrink-0" />
              <SideNavLabel name={dir} />
            </p>
          )}
          {list.map((f) => {
            const name = f.rel.slice(f.rel.lastIndexOf('/') + 1)
            return (
              <button
                key={f.path}
                onClick={() => onSelect(f.path)}
                aria-current={selected === f.path ? 'true' : undefined}
                className={cn(
                  'flex w-full items-center gap-2 px-3 py-1 text-left text-[12.5px]',
                  dir && 'pl-6',
                  selected === f.path ? 'bg-surface-3 text-fg' : 'text-fg-muted hover:bg-surface-2 hover:text-fg',
                )}
                title={f.path}
              >
                {f.format ? <FileCode2 className={cn('size-3.5 shrink-0', selected === f.path ? 'text-accent' : 'text-fg-subtle')} /> : <FileText className="size-3.5 shrink-0 text-fg-subtle" />}
                <SideNavLabel name={name} title={f.path} className="mono" />
                {f.drift && (
                  <Tip content="Changed outside EasyIMS; not yet recorded">
                    <AlertTriangle className="size-3 shrink-0 text-warn" />
                  </Tip>
                )}
                {f.in_draft && (
                  <Tip content="Has unapplied changes">
                    <span className="size-1.5 shrink-0 rounded-full bg-warn" />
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

/**
 * A component's page. Components that share a page (DNS and the hosts file;
 * Redis and MariaDB) get tabs on top; each tab is the component's own URL.
 */
export function ComponentPage() {
  const { component } = useParams({ strict: false }) as { component: string }
  const page = tabbedPageOf(component)
  const comps = useQuery({ queryKey: ['components'], queryFn: () => unwrap(api.GET('/config/components')), staleTime: 15_000 })
  const banner = component === 'dns' ? <DNSBanner className="m-3 shrink-0" /> : null
  if (!page) return <ComponentBody component={component} />
  const present = new Set((comps.data ?? []).map((x) => x.name))
  const tabs = page.tabs.filter((t) => !comps.data || present.has(t.name))
  const siblings =
    tabs.length > 1
      ? { title: page.title, items: tabs.map((t) => ({ name: t.name, label: t.label, draft: !!comps.data?.find((x) => x.name === t.name)?.has_draft })) }
      : undefined
  return (
    <div className="flex h-full flex-col">
      {banner}
      <div className="min-h-0 flex-1">
        <ComponentBody key={component} component={component} siblings={siblings} />
      </div>
    </div>
  )
}

function ComponentBody({ component, siblings }: { component: string; siblings?: { title: string; items: { name: string; label: string; draft: boolean }[] } }) {
  const navigate = useNavigate()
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
  // The whole component's routing flowchart (CSCFs), instead of one file.
  const [flowAll, setFlowAll] = useState(false)
  const [buffer, setBuffer] = useState<string>()
  const [jumpLine, setJumpLine] = useState<number>()
  const [reviewOpen, setReviewOpen] = useState(false)
  const [historyOpen, setHistoryOpen] = useState(false)
  const [historyTab, setHistoryTab] = useState<HistoryTab>('versions')
  const openHistory = (tab: HistoryTab) => {
    setHistoryTab(tab)
    setHistoryOpen(true)
  }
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

  // Routing-only scripts open in Flow; Flow is offered for CSCF scripts only.
  const flowFor = useRef<string | undefined>(undefined)
  const flowOk = flowCapable(component, file.data)
  useEffect(() => {
    const d = file.data
    if (!d) return
    const fresh = flowFor.current !== d.path
    flowFor.current = d.path
    const canFlow = flowCapable(component, d)
    if (fresh && preferFlow(component, d)) setMode('flow')
    else
      setMode((m) =>
        m === 'flow' && (!canFlow || (fresh && !hasRoutes(d.draft ?? d.live))) ? (d.format ? 'settings' : 'advanced') : m !== 'flow' && !d.format ? 'advanced' : m,
      )
  }, [file.data, component])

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
      flowFor.current = match.path // a jump opens the editor, not the file's default view
      setFlowAll(false)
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
  // The component's views are a second navbar (Settings, Advanced, Flow); components that share a page (DNS and the
  // hosts file; Redis and MariaDB) are listed above them, each its own URL.
  const group = siblings ? 'View' : undefined
  const sections: SectionItem<string>[] = [
    ...(siblings?.items.map((t) => ({ id: `comp:${t.name}`, label: t.label, group: siblings.title, ...(t.draft ? { badge: 'Draft', tone: 'warn' as const } : {}) })) ?? []),
    { id: 'settings', label: 'Settings', group, hidden: !file.data?.format },
    { id: 'advanced', label: 'Advanced', group },
    ...(isCscf(component) ? [{ id: 'flow', label: 'Flow', group, hidden: !flowOk }] : []),
  ]
  const onSection = (id: string) => {
    if (id.startsWith('comp:')) void navigate({ to: '/config/$component', params: { component: id.slice(5) } })
    else void switchMode(id as Mode)
  }

  return (
    <SectionLayout id="config" title={c.title} sections={sections} current={mode} onSelect={onSection}>
    <div className="flex h-full flex-col">
      {/* Header */}
      <div className="flex flex-wrap items-center gap-x-6 gap-y-2 border-b border-line bg-surface/50 px-5 py-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <h1 className="text-[17px] font-semibold tracking-tight">{c.title}</h1>
            <ComponentDocs component={component} catalogTitle={docs.data?.title} catalogSources={docs.data?.sources} />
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
          <Button variant="secondary" size="sm" onClick={() => openHistory('versions')} title="Versions of this component, with one-click rollback">
            <History className="size-3.5" /> History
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
          <SideNav id={`config.${component}`} count={files.length} className="border-r border-line bg-surface/40">
            {/* The file list is navigation: it stays usable on a read-only (owned) page. */}
            <div data-owned-allow data-keep-enabled>
              {isCscf(component) && (
                <button
                  onClick={() => setFlowAll(true)}
                  aria-current={flowAll ? 'true' : undefined}
                  className={cn('flex w-full items-center gap-2 border-b border-line px-3 py-2 text-left text-[12.5px]', flowAll ? 'bg-surface-3 text-fg' : 'text-fg-muted hover:bg-surface-2 hover:text-fg')}
                  title={`Flowchart of every ${c.title} routing script, with explanations`}
                >
                  <Workflow className={cn('size-3.5 shrink-0', flowAll ? 'text-accent' : 'text-fg-subtle')} />
                  <SideNavLabel name="Routing flow" title={`Flowchart of every ${c.title} routing script, with explanations`} className="font-medium" />
                  <span className="shrink-0 text-[11px] text-fg-subtle">all scripts</span>
                </button>
              )}
              <FileTree
                files={files}
                selected={flowAll ? undefined : selected}
                onSelect={(p) => {
                  setFlowAll(false)
                  setSelected(p)
                }}
              />
            </div>
          </SideNav>
          {flowAll ? (
            <section className="flex min-w-0 flex-1 flex-col">
              <Suspense fallback={<div className="grid h-full place-items-center"><Spinner /></div>}>
                <FlowView component={component} title={c.title} files={files} entry={c.entry} onOpenInEditor={jumpToFile} />
              </Suspense>
            </section>
          ) : (
          <section className="flex min-w-0 flex-1 flex-col">
            {/* File toolbar */}
            <div className="flex flex-wrap items-center gap-3 border-b border-line px-4 py-2">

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
                <Button variant="ghost" size="sm" onClick={() => openHistory('file')} title="Revisions of this file, with one-click rollback">
                  <History className="size-3.5" /> File history
                </Button>
              </div>
            </div>
            {file.data?.rebased && (
              <div className="flex flex-wrap items-center gap-2 border-b border-info/30 bg-info-soft px-4 py-1.5 text-[12.5px] text-fg">
                <Info className="size-3.5 shrink-0 text-info" />
                <span className="min-w-0 flex-1">{REBASED_NOTE}</span>
                <Button variant="ghost" size="sm" onClick={() => openHistory('file')}>
                  <History className="size-3.5" /> Open the history
                </Button>
              </div>
            )}
            {!!file.data?.conflicts?.length && (
              <div className="flex items-center gap-2 border-b border-warn/30 bg-warn-soft px-4 py-1.5 text-[12.5px] text-warn">
                <AlertTriangle className="size-3.5 shrink-0" /> This file was changed outside EasyIMS on lines your draft also changes ({file.data.conflicts.length} place{file.data.conflicts.length === 1 ? '' : 's'}). Review &amp; apply asks which lines to keep; the live (hand-edited) lines are the default.
              </div>
            )}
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
                mode === 'flow' && flowOk ? (
                  <Suspense fallback={<div className="grid h-full place-items-center"><Spinner /></div>}>
                    <FlowView component={component} title={c.title} files={files} entry={c.entry} focus={selected} onOpenInEditor={jumpToFile} />
                  </Suspense>
                ) : mode === 'settings' && file.data.format ? (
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
          )}
        </div>
      )}

      <PageActionBar className="mt-0 shrink-0">
            {draftFiles > 0 && canWrite && (
        <Button variant="ghost" size="sm" onClick={() => setDiscardOpen(true)}>
          <Trash2 className="size-3.5" /> Discard draft
        </Button>
      )}
      <Button variant="primary" disabled={!draftFiles || !canWrite || c.busy} onClick={() => setReviewOpen(true)}>
        Review & apply{draftFiles ? ` · ${draftFiles} file${draftFiles > 1 ? 's' : ''}` : ''}
      </Button>
      </PageActionBar>

      {reviewOpen && <ReviewDialog component={c} open={reviewOpen} onOpenChange={setReviewOpen} onJump={jumpToFile} onOpenHistory={() => openHistory('file')} />}
      {historyOpen && (
        <HistoryDialog
          component={component}
          title={c.title}
          open={historyOpen}
          onOpenChange={setHistoryOpen}
          tab={historyTab}
          onTabChange={setHistoryTab}
          file={
            selected && file.data
              ? { path: selected, rel: file.data.rel, live: file.data.live, language: file.data.language, drift: file.data.drift }
              : undefined
          }
          canWrite={canWrite}
          drift={files.some((f) => f.drift)}
        />
      )}
      <Confirm open={discardOpen} onOpenChange={setDiscardOpen} title="Discard the whole draft?" danger confirmLabel="Discard" loading={discard.isPending} onConfirm={() => discard.mutate(undefined)}>
        Unapplied changes to {draftFiles} file{draftFiles === 1 ? '' : 's'} of {c.title} will be lost. The live configuration isn't affected.
      </Confirm>
    </div>
    </SectionLayout>
  )
}
