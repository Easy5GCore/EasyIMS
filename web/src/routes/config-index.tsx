import { Link } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { AlertTriangle, ChevronRight, FileCog } from 'lucide-react'
import { api, unwrap } from '@/lib/api'
import { Page } from '@/components/layout/AppShell'
import { Badge, Card, ErrorBox, PageHeader, Spinner } from '@/components/ui'
import { useDNSServers } from '@/components/dns/shared'

const groupTitle: Record<string, string> = { ims: 'IMS core', hss: 'Subscriber data', media: 'Media', pstn: 'PSTN Breakout', sms: 'SMS', mmtel: 'MMTel services', charging: 'Charging', data: 'Databases', host: 'Host', monitoring: 'Monitoring' }

export function ConfigIndexPage() {
  const { data: all, error, isLoading } = useQuery({ queryKey: ['components'], queryFn: () => unwrap(api.GET('/config/components')) })
  // After the DNS handover BIND is stopped: its card goes (the DNS page has it).
  const dns = useDNSServers()
  const data = (all ?? []).filter((c) => !(c.name === 'dns' && dns.data?.mode === 'easydns'))
  return (
    <Page>
      <PageHeader
        icon={<FileCog className="size-4.5" />}
        title="Configuration"
        description="Every setting of every component, as settings or as the files themselves. Changes go to a draft; nothing is live until it's reviewed, validated and applied."
      />
      <ErrorBox error={error} className="mb-4" />
      {isLoading ? (
        <Spinner />
      ) : (
        <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
          {data.map((c) => {
            const drift = c.files.filter((f) => f.drift).length
            return (
              <Link key={c.name} to="/config/$component" params={{ component: c.name }}>
                <Card className="group h-full px-4 py-3.5 transition-colors hover:border-line-strong hover:bg-surface-2">
                  <div className="flex items-center gap-2">
                    <p className="text-[14px] font-semibold">{c.title}</p>
                    <Badge>{groupTitle[c.group] ?? c.group}</Badge>
                    <ChevronRight className="ml-auto size-4 text-fg-subtle group-hover:text-accent" />
                  </div>
                  <p className="mono mt-1 truncate text-[12px] text-fg-subtle">{c.root || c.files.map((f) => f.path).join(', ')}</p>
                  <div className="mt-3 flex flex-wrap items-center gap-2 text-[12px] text-fg-muted">
                    <span>
                      {c.files.length} file{c.files.length === 1 ? '' : 's'}
                    </span>
                    {c.has_draft && <Badge tone="warn">unapplied draft</Badge>}
                    {drift > 0 && (
                      <Badge tone="warn">
                        <AlertTriangle className="size-3" /> changed outside EasyIMS
                      </Badge>
                    )}
                    {c.busy && <Badge tone="info">applying</Badge>}
                    {c.error && <Badge tone="err">{c.error}</Badge>}
                    {!c.files.length && !c.error && <Badge>not provisioned</Badge>}
                  </div>
                </Card>
              </Link>
            )
          })}
        </div>
      )}
    </Page>
  )
}
