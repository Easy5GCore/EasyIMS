import { useEffect, useState, type ReactNode } from 'react'
import { Link, useRouterState } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import {
  Activity,
  ChevronDown,
  FileCog,
  Gauge,
  KeyRound,
  ListChecks,
  LogOut,
  ScrollText,
  Server,
  ShieldCheck,
  User as UserIcon,
  Users,
  Phone,
  Database,
  Radio,
  Network,
} from 'lucide-react'
import { api, unwrap } from '@/lib/api'
import { useCan, useLogout, useMe } from '@/lib/auth'
import { socket } from '@/lib/ws'
import { cn } from '@/lib/utils'
import { Dot, Menu, MenuItem, MenuSeparator, Tip } from '@/components/ui'

type NavItem = { to: string; label: string; icon: ReactNode; perm?: string; exact?: boolean }

const groupIcon: Record<string, ReactNode> = {
  ims: <Phone className="size-3.5" />,
  hss: <Database className="size-3.5" />,
  media: <Radio className="size-3.5" />,
  data: <Database className="size-3.5" />,
  host: <Network className="size-3.5" />,
}

function NavLink({ item }: { item: NavItem }) {
  const path = useRouterState({ select: (s) => s.location.pathname })
  const active = item.exact ? path === item.to : path === item.to || path.startsWith(item.to + '/')
  return (
    <Link
      to={item.to}
      className={cn(
        'group flex h-8 items-center gap-2.5 rounded-md px-2.5 text-[13px] font-medium transition-colors',
        active ? 'bg-surface-3 text-fg' : 'text-fg-muted hover:bg-surface-2 hover:text-fg',
      )}
    >
      <span className={cn('shrink-0', active ? 'text-accent' : 'text-fg-subtle group-hover:text-fg-muted')}>{item.icon}</span>
      <span className="truncate">{item.label}</span>
    </Link>
  )
}

function ComponentNav() {
  const can = useCan()
  const path = useRouterState({ select: (s) => s.location.pathname })
  const { data } = useQuery({
    queryKey: ['components'],
    queryFn: () => unwrap(api.GET('/config/components')),
    enabled: can('config.read'),
    staleTime: 15_000,
  })
  if (!can('config.read')) return null
  return (
    <div className="mt-5">
      <p className="label-caps mb-1.5 px-2.5">Components</p>
      <div className="space-y-px">
        {(data ?? []).map((c) => {
          const to = `/config/${c.name}`
          const active = path === to || path.startsWith(to + '/')
          return (
            <Link
              key={c.name}
              to="/config/$component"
              params={{ component: c.name }}
              className={cn(
                'flex h-7.5 items-center gap-2.5 rounded-md px-2.5 text-[13px] transition-colors',
                active ? 'bg-surface-3 text-fg' : 'text-fg-muted hover:bg-surface-2 hover:text-fg',
              )}
            >
              <span className={active ? 'text-accent' : 'text-fg-subtle'}>{groupIcon[c.group] ?? <FileCog className="size-3.5" />}</span>
              <span className="flex-1 truncate">{c.title}</span>
              {c.has_draft && (
                <Tip content="Unapplied changes">
                  <span className="size-1.5 rounded-full bg-warn" />
                </Tip>
              )}
              {c.busy && <span className="size-1.5 animate-pulse rounded-full bg-info" />}
            </Link>
          )
        })}
      </div>
    </div>
  )
}

function SocketStatus() {
  const [up, setUp] = useState(socket.up)
  useEffect(() => {
    const off = socket.onStatus(setUp)
    return () => {
      off()
    }
  }, [])
  return (
    <Tip content={up ? 'Live updates connected' : 'Live updates idle or reconnecting'} side="bottom">
      <span className="flex items-center gap-1.5 text-[12px] text-fg-subtle">
        <Dot tone={up ? 'ok' : 'neutral'} />
        live
      </span>
    </Tip>
  )
}

export function AppShell({ children }: { children: ReactNode }) {
  const { data: me } = useMe()
  const can = useCan()
  const logout = useLogout()
  const { data: sys } = useQuery({
    queryKey: ['system'],
    queryFn: () => unwrap(api.GET('/system')),
    enabled: can('system.read'),
    refetchInterval: 30_000,
  })

  const nav: NavItem[] = [
    { to: '/', label: 'Overview', icon: <Gauge className="size-4" />, exact: true },
    { to: '/services', label: 'Services', icon: <Server className="size-4" />, perm: 'services.read' },
    { to: '/logs', label: 'Logs', icon: <ScrollText className="size-4" />, perm: 'logs.read' },
    { to: '/config', label: 'Configuration', icon: <FileCog className="size-4" />, perm: 'config.read', exact: true },
    { to: '/jobs', label: 'Jobs', icon: <ListChecks className="size-4" />, perm: 'jobs.read' },
    { to: '/audit', label: 'Audit log', icon: <ShieldCheck className="size-4" />, perm: 'audit.read' },
    { to: '/users', label: 'Users & access', icon: <Users className="size-4" />, perm: 'users.manage' },
    { to: '/secrets', label: 'Secrets', icon: <KeyRound className="size-4" />, perm: 'config.read' },
  ]

  return (
    <div className="flex h-full">
      <aside className="flex w-60 shrink-0 flex-col border-r border-line bg-surface">
        <div className="flex h-13 items-center gap-2.5 border-b border-line px-4">
          <img src="/favicon.svg" alt="" className="size-6" />
          <div className="leading-tight">
            <p className="text-[14px] font-semibold tracking-tight">EasyIMS</p>
            <p className="text-[11px] text-fg-subtle">VoLTE · VoNR</p>
          </div>
        </div>
        <nav className="flex-1 overflow-y-auto px-2.5 py-3">
          <div className="space-y-px">
            {nav.filter((n) => !n.perm || can(n.perm)).map((n) => (
              <NavLink key={n.to} item={n} />
            ))}
          </div>
          <ComponentNav />
        </nav>
        <div className="border-t border-line px-4 py-2.5 text-[11.5px] text-fg-subtle">
          <span className="mono">{sys?.version ?? ''}</span>
        </div>
      </aside>

      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-13 shrink-0 items-center justify-between border-b border-line bg-surface/60 px-5">
          <div className="flex items-center gap-3 text-[13px]">
            <Activity className="size-4 text-fg-subtle" />
            <span className="font-medium">{sys?.host?.hostname ?? '—'}</span>
            {sys?.host && <span className="text-fg-subtle">{sys.host.os}</span>}
            {sys && !sys.db_ok && <span className="text-err">database unreachable</span>}
            {sys?.agent_error && <span className="text-err">agent unreachable</span>}
          </div>
          <div className="flex items-center gap-4">
            <SocketStatus />
            <Menu
              trigger={
                <button className="flex h-8 items-center gap-2 rounded-md px-2 text-[13px] text-fg-muted hover:bg-surface-3 hover:text-fg">
                  <span className="grid size-6 place-items-center rounded-full bg-accent-soft text-[11px] font-semibold uppercase text-accent">
                    {(me?.display_name || me?.username || '?').slice(0, 1)}
                  </span>
                  <span>{me?.display_name || me?.username}</span>
                  <ChevronDown className="size-3.5" />
                </button>
              }
            >
              <MenuItem onSelect={() => (window.location.href = '/profile')}>
                <UserIcon className="size-4" /> Profile & security
              </MenuItem>
              <MenuSeparator />
              <MenuItem onSelect={logout}>
                <LogOut className="size-4" /> Sign out
              </MenuItem>
            </Menu>
          </div>
        </header>
        <main className="min-h-0 flex-1 overflow-y-auto">{children}</main>
      </div>
    </div>
  )
}

export function Page({ children, wide, className }: { children: ReactNode; wide?: boolean; className?: string }) {
  return <div className={cn('mx-auto px-6 py-6', wide ? 'max-w-none' : 'max-w-[1240px]', className)}>{children}</div>
}
