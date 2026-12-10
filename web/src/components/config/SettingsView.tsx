import { useEffect, useMemo, useState } from 'react'
import { ChevronRight, Code2, Lock, Search } from 'lucide-react'
import type { Setting } from '@/lib/api'
import { cn } from '@/lib/utils'
import { Badge, Empty, Input, Select, Switch, Tip } from '@/components/ui'

export type SettingChange = { key: string; value: string; enabled: boolean; type?: string }

const kindOrder = ['define', 'substdef', 'substdefs', 'subst', 'core', 'loadmodule', 'modparam', 'yaml', 'ini']
const kindTitle: Record<string, string> = {
  define: 'Defines',
  substdef: 'Substitutions',
  substdefs: 'Substitutions',
  subst: 'Substitutions',
  core: 'Core parameters',
  loadmodule: 'Modules',
}

function groupOf(s: Setting) {
  if (s.kind === 'modparam') return `Module · ${s.section}`
  if (s.kind === 'yaml') return s.section ? s.section : 'Top level'
  if (s.kind === 'ini') return s.section ? `[${s.section}]` : 'Global'
  return kindTitle[s.kind] ?? s.kind
}

function groupRank(s: Setting) {
  const i = kindOrder.indexOf(s.kind)
  return i < 0 ? 99 : i
}

function ValueEditor({ s, disabled, onCommit }: { s: Setting; disabled: boolean; onCommit: (v: string) => void }) {
  const [v, setV] = useState(s.value)
  useEffect(() => setV(s.value), [s.value])

  if (s.secret) {
    return (
      <Tip content="Stored encrypted. Change it under Secrets; it's inserted only when the file is written.">
        <span className="inline-flex h-7.5 items-center gap-1.5 rounded-md border border-warn/30 bg-warn-soft px-2 text-[12px] text-warn">
          <Lock className="size-3" /> secret
        </span>
      </Tip>
    )
  }
  if (s.type === 'flag') {
    return <span className="text-[12px] text-fg-subtle">{s.kind === 'loadmodule' ? <span className="mono">{s.value}</span> : 'switch'}</span>
  }
  if (s.type === 'bool') {
    const lower = v.toLowerCase()
    const pairs: Record<string, [string, string]> = { yes: ['yes', 'no'], no: ['yes', 'no'], on: ['on', 'off'], off: ['on', 'off'], true: ['true', 'false'], false: ['true', 'false'] }
    const [t, f] = pairs[lower] ?? ['true', 'false']
    return (
      <Select
        value={lower}
        disabled={disabled}
        onChange={(e) => {
          setV(e.target.value)
          onCommit(e.target.value)
        }}
        className="h-7.5 w-28"
      >
        <option value={t}>{t}</option>
        <option value={f}>{f}</option>
      </Select>
    )
  }
  const commit = () => {
    if (v !== s.value) onCommit(v)
  }
  return (
    <Input
      value={v}
      disabled={disabled}
      inputMode={s.type === 'int' ? 'numeric' : undefined}
      onChange={(e) => setV(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === 'Enter') commit()
        if (e.key === 'Escape') setV(s.value)
      }}
      className={cn('mono h-7.5 text-[12.5px]', s.type === 'int' ? 'w-36' : 'w-full', s.type === 'raw' && 'text-info')}
      spellCheck={false}
    />
  )
}

export function SettingsView({
  settings,
  canEdit,
  onChange,
  onJumpToLine,
  parseError,
}: {
  settings: Setting[]
  canEdit: boolean
  onChange: (c: SettingChange) => void
  onJumpToLine: (line: number) => void
  parseError?: string
}) {
  const [q, setQ] = useState('')
  const [only, setOnly] = useState<'all' | 'changed' | 'enabled'>('all')
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({})

  const groups = useMemo(() => {
    const ql = q.trim().toLowerCase()
    const list = settings.filter((s) => {
      if (only === 'changed' && !s.changed) return false
      if (only === 'enabled' && !s.enabled) return false
      if (!ql) return true
      return s.name.toLowerCase().includes(ql) || s.value.toLowerCase().includes(ql) || (s.section ?? '').toLowerCase().includes(ql) || (s.comment ?? '').toLowerCase().includes(ql)
    })
    const m = new Map<string, { rank: number; items: Setting[] }>()
    for (const s of list) {
      const g = groupOf(s)
      const e = m.get(g) ?? { rank: groupRank(s), items: [] }
      e.items.push(s)
      m.set(g, e)
    }
    return [...m.entries()].sort((a, b) => a[1].rank - b[1].rank || a[0].localeCompare(b[0]))
  }, [settings, q, only])

  const changedCount = settings.filter((s) => s.changed).length

  if (parseError) {
    return (
      <Empty icon={<Code2 className="size-6" />} title="This file can't be shown as settings right now">
        <p className="mono mt-1 text-err">{parseError}</p>
        <p className="mt-2">Fix it in Advanced mode.</p>
      </Empty>
    )
  }

  return (
    <div className="flex h-full flex-col">
      <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-2.5">
        <div className="relative">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-fg-subtle" />
          <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder={`Search ${settings.length} settings…`} className="h-7.5 w-72 pl-8" />
        </div>
        <Select value={only} onChange={(e) => setOnly(e.target.value as typeof only)} className="h-7.5">
          <option value="all">All settings</option>
          <option value="changed">Changed in draft ({changedCount})</option>
          <option value="enabled">Enabled only</option>
        </Select>
        <span className="ml-auto text-[12px] text-fg-subtle">Changes are saved to the draft. Nothing is live until you apply.</span>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {groups.length === 0 ? (
          <Empty title={settings.length ? 'No settings match' : 'No settings found in this file'}>
            {!settings.length && 'Edit it in Advanced mode.'}
          </Empty>
        ) : (
          groups.map(([g, { items }]) => {
            const isCollapsed = collapsed[g]
            return (
              <section key={g} className="border-b border-line/70">
                <button
                  onClick={() => setCollapsed((c) => ({ ...c, [g]: !c[g] }))}
                  className="sticky top-0 z-10 flex w-full items-center gap-2 bg-surface/95 px-4 py-2 text-left backdrop-blur"
                >
                  <ChevronRight className={cn('size-3.5 text-fg-subtle transition-transform', !isCollapsed && 'rotate-90')} />
                  <span className="text-[12.5px] font-semibold text-fg">{g}</span>
                  <span className="text-[12px] text-fg-subtle">{items.length}</span>
                  {items.some((s) => s.changed) && <Badge tone="warn">changed</Badge>}
                </button>
                {!isCollapsed && (
                  <div className="pb-1">
                    {items.map((s) => (
                      <div
                        key={s.key}
                        className={cn(
                          'grid grid-cols-[34px_minmax(180px,300px)_1fr_auto] items-center gap-3 px-4 py-1.5 hover:bg-surface-2/60',
                          s.changed && 'bg-warn-soft/40',
                          !s.enabled && 'opacity-60',
                        )}
                      >
                        <div className="flex justify-center">
                          {s.kind === 'yaml' ? null : (
                            <Switch
                              checked={s.enabled}
                              disabled={!canEdit}
                              label={s.enabled ? `Disable ${s.name}` : `Enable ${s.name}`}
                              onCheckedChange={(en) => onChange({ key: s.key, value: s.value, enabled: en })}
                            />
                          )}
                        </div>
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5">
                            <span className="mono truncate text-[12.5px] text-fg" title={s.name}>
                              {s.name}
                            </span>
                            {s.new && <Badge tone="accent">new</Badge>}
                          </div>
                          <div className="mt-0.5 flex flex-wrap items-center gap-1">
                            {s.condition?.map((c) => (
                              <Tip key={c} content={c.startsWith('!') ? `Only used when ${c.slice(1)} is not defined` : `Only used when ${c} is defined`}>
                                <span className="mono rounded bg-surface-3 px-1 text-[10.5px] text-fg-subtle">{c.startsWith('!') ? `!${c.slice(1)}` : c}</span>
                              </Tip>
                            ))}
                            {s.comment && (
                              <span className="truncate text-[11.5px] text-fg-subtle" title={s.comment}>
                                {s.comment.replace(/^(\/\/|#)\s*/, '')}
                              </span>
                            )}
                          </div>
                        </div>
                        <div className="min-w-0">
                          <ValueEditor s={s} disabled={!canEdit || !s.enabled} onCommit={(v) => onChange({ key: s.key, value: v, enabled: s.enabled })} />
                        </div>
                        <button
                          onClick={() => onJumpToLine(s.line)}
                          className="mono rounded px-1.5 py-0.5 text-[11px] text-fg-subtle hover:bg-surface-3 hover:text-accent"
                          title="Show in Advanced mode"
                        >
                          L{s.line}
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </section>
            )
          })
        )}
      </div>
    </div>
  )
}
