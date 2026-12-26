import { useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { MoreHorizontal, Play, RefreshCw, RotateCw, ScrollText, Server, Square } from 'lucide-react'
import { api, errorMessage, unwrap, type ServiceInfo } from '@/lib/api'
import { useCan } from '@/lib/auth'
import { fmtBytes, fmtRelative } from '@/lib/utils'
import { Page } from '@/components/layout/AppShell'
import { Badge, Button, Card, Confirm, Dot, Empty, ErrorBox, Menu, MenuItem, MenuSeparator, PageHeader, Spinner, Table, Td, Th } from '@/components/ui'
import { useLiveQuery } from '@/lib/live'

export function serviceTone(s: { active_state: string; load_state: string }) {
  if (s.load_state === 'not-found') return 'neutral' as const
  switch (s.active_state) {
    case 'active':
      return 'ok' as const
    case 'failed':
      return 'err' as const
    case 'activating':
    case 'deactivating':
    case 'reloading':
      return 'warn' as const
  }
  return 'neutral' as const
}

/** Units that run only on demand: easyims-net-guard runs while a network change waits for confirmation. */
const onDemandUnits = new Set(['easyims-net-guard.service'])

/** idleByDesign: stopped and meant to be: not enabled at boot (an optional component that is switched off, such as the charging gateway) or an on-demand unit. The Services page and the Overview count only the other units. */
export function idleByDesign(s: { name: string; active_state: string; load_state: string; unit_file_state: string }) {
  if (s.load_state === 'not-found' || s.active_state !== 'inactive') return false
  return onDemandUnits.has(s.name) || (s.unit_file_state !== 'enabled' && s.unit_file_state !== 'enabled-runtime')
}

export function serviceLabel(s: { name: string; active_state: string; sub_state: string; load_state: string; unit_file_state: string }) {
  if (s.load_state === 'not-found') return 'not installed'
  if (idleByDesign(s)) return 'idle (not in use)'
  return s.sub_state && s.sub_state !== s.active_state ? `${s.active_state} (${s.sub_state})` : s.active_state
}

type Action = 'start' | 'stop' | 'restart' | 'reload' | 'enable' | 'disable'

export function useServices() {
  return useLiveQuery({ topic: "status:services", queryKey: ['services'], queryFn: () => unwrap(api.GET('/services')), refetchInterval: 5000 })
}

export function ServicesPage() {
  const can = useCan()
  const qc = useQueryClient()
  const { data, error, isLoading, refetch, isFetching } = useServices()
  const [pending, setPending] = useState<{ unit: ServiceInfo; action: Action }>()

  const act = useMutation({
    mutationFn: ({ unit, action }: { unit: string; action: Action }) =>
      unwrap(api.POST('/services/{unit}/action', { params: { path: { unit } }, body: { action } })),
    onSuccess: (r) => {
      if (r.result === 'done') toast.success(`${r.action} ${r.unit}: done`)
      else toast.error(`${r.action} ${r.unit}: ${r.result}`)
      qc.invalidateQueries({ queryKey: ['services'] })
    },
    onError: (e) => toast.error(errorMessage(e)),
    onSettled: () => setPending(undefined),
  })

  const disruptive = (a: Action) => a === 'stop' || a === 'restart' || a === 'disable'
  const run = (unit: ServiceInfo, action: Action) => (disruptive(action) ? setPending({ unit, action }) : act.mutate({ unit: unit.name, action }))

  const groups = new Map<string, ServiceInfo[]>()
  for (const s of data ?? []) {
    const k = s.group || 'other'
    groups.set(k, [...(groups.get(k) ?? []), s])
  }
  const order = ['ims', 'hss', 'media', 'pstn', 'sms', 'mmtel', 'data', 'host', 'monitoring', 'management']
  const groupTitle: Record<string, string> = { ims: 'IMS core', hss: 'Subscriber data', media: 'Media', pstn: 'PSTN Breakout', sms: 'SMS', mmtel: 'MMTel services', charging: 'Charging', data: 'Databases', host: 'Host', monitoring: 'Monitoring', management: 'EasyIMS' }

  return (
    <Page>
      <PageHeader
        icon={<Server className="size-4.5" />}
        title="Services"
        description="Every systemd unit EasyIMS manages. Restarts are recorded in the audit log."
        actions={
          <Button variant="ghost" size="sm" onClick={() => refetch()} loading={isFetching}>
            <RefreshCw className="size-3.5" /> Refresh
          </Button>
        }
      />
      <ErrorBox error={error} className="mb-4" />
      {isLoading ? (
        <div className="grid h-40 place-items-center">
          <Spinner />
        </div>
      ) : !data?.length ? (
        <Card>
          <Empty icon={<Server className="size-6" />} title="No services">
            The agent didn't report any managed units.
          </Empty>
        </Card>
      ) : (
        <div className="space-y-4">
          {[...groups.entries()]
            .sort((a, b) => order.indexOf(a[0]) - order.indexOf(b[0]))
            .map(([g, list]) => (
              <Card key={g}>
                <div className="border-b border-line px-4 py-2.5">
                  <p className="label-caps">{groupTitle[g] ?? g}</p>
                </div>
                <Table>
                  <thead>
                    <tr>
                      <Th className="w-[34%]">Service</Th>
                      <Th>State</Th>
                      <Th>Since</Th>
                      <Th>Restarts</Th>
                      <Th>Memory</Th>
                      <Th>Boot</Th>
                      <Th className="w-28 text-right">Actions</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {list.map((s) => (
                      <tr key={s.name} className="hover:bg-surface-2/60">
                        {/* Truncates within the header's 34%, so long unit names and descriptions leave the actions in the card. */}
                        <Td className="max-w-0">
                          <div className="flex items-center gap-2.5">
                            <Dot tone={serviceTone(s)} pulse={s.active_state === 'activating'} />
                            <div className="min-w-0">
                              <p className="mono truncate text-[12.5px] text-fg" title={s.name}>{s.name}</p>
                              <p className="truncate text-[12px] text-fg-subtle" title={s.description || s.title}>{s.description || s.title}</p>
                            </div>
                          </div>
                        </Td>
                        <Td>
                          <Badge tone={serviceTone(s)}>{serviceLabel(s)}</Badge>
                        </Td>
                        <Td className="text-fg-muted">{s.active_state === 'active' ? fmtRelative(s.active_since) : '—'}</Td>
                        <Td className={s.n_restarts > 0 ? 'text-warn' : 'text-fg-muted'}>{s.n_restarts}</Td>
                        <Td className="text-fg-muted">{s.memory_current ? fmtBytes(s.memory_current) : '—'}</Td>
                        <Td>
                          <span className="text-[12px] text-fg-muted">{s.unit_file_state || '—'}</span>
                        </Td>
                        <Td className="text-right">
                          <div className="flex items-center justify-end gap-1">
                            {can('logs.read') && (
                              <Link to="/logs" search={{ unit: s.name }} className="rounded p-1.5 text-fg-subtle hover:bg-surface-3 hover:text-fg" title="Logs">
                                <ScrollText className="size-3.5" />
                              </Link>
                            )}
                            {can('services.control') && s.load_state !== 'not-found' && (
                              <Menu
                                trigger={
                                  <Button variant="ghost" size="icon" aria-label="Actions">
                                    <MoreHorizontal className="size-4" />
                                  </Button>
                                }
                              >
                                {s.active_state !== 'active' && (
                                  <MenuItem onSelect={() => run(s, 'start')}>
                                    <Play className="size-3.5" /> Start
                                  </MenuItem>
                                )}
                                <MenuItem onSelect={() => run(s, 'restart')}>
                                  <RotateCw className="size-3.5" /> Restart
                                </MenuItem>
                                {s.can_reload && s.active_state === 'active' && (
                                  <MenuItem onSelect={() => run(s, 'reload')}>
                                    <RefreshCw className="size-3.5" /> Reload
                                  </MenuItem>
                                )}
                                {s.active_state === 'active' && (
                                  <MenuItem danger onSelect={() => run(s, 'stop')}>
                                    <Square className="size-3.5" /> Stop
                                  </MenuItem>
                                )}
                                <MenuSeparator />
                                {s.unit_file_state === 'enabled' ? (
                                  <MenuItem onSelect={() => run(s, 'disable')}>Don't start at boot</MenuItem>
                                ) : (
                                  <MenuItem onSelect={() => run(s, 'enable')}>Start at boot</MenuItem>
                                )}
                              </Menu>
                            )}
                          </div>
                        </Td>
                      </tr>
                    ))}
                  </tbody>
                </Table>
              </Card>
            ))}
        </div>
      )}
      <Confirm
        open={!!pending}
        onOpenChange={(v) => !v && setPending(undefined)}
        title={pending ? `${pending.action[0].toUpperCase()}${pending.action.slice(1)} ${pending.unit.title || pending.unit.name}?` : ''}
        danger={pending?.action === 'stop'}
        confirmLabel={pending ? pending.action[0].toUpperCase() + pending.action.slice(1) : ''}
        loading={act.isPending}
        onConfirm={() => pending && act.mutate({ unit: pending.unit.name, action: pending.action })}
      >
        {pending?.action === 'disable' ? (
          <p>The service will not start automatically after a reboot. It keeps running now.</p>
        ) : (
          <p>
            <span className="mono">{pending?.unit.name}</span> will be {pending?.action === 'stop' ? 'stopped' : 'restarted'}. Calls and registrations it
            handles may be interrupted.
          </p>
        )}
      </Confirm>
    </Page>
  )
}
