import { Link, useParams } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { ListChecks } from 'lucide-react'
import { api, unwrap } from '@/lib/api'
import { fmtTime } from '@/lib/utils'
import { Page } from '@/components/layout/AppShell'
import { Badge, Card, CardHeader, Empty, ErrorBox, PageHeader, Spinner, Table, Td, Th } from '@/components/ui'
import { JobSteps, jobStatusLabel, jobTone, useJob } from '@/components/config/JobProgress'

export function JobsPage() {
  const { data, error, isLoading } = useQuery({ queryKey: ['jobs'], queryFn: () => unwrap(api.GET('/jobs', { params: { query: { limit: 200 } } })), refetchInterval: 5000 })
  return (
    <Page>
      <PageHeader icon={<ListChecks className="size-4.5" />} title="Jobs" description="Long-running operations: configuration applies, provisioning and upgrades." />
      <ErrorBox error={error} className="mb-4" />
      <Card>
        {isLoading ? (
          <Spinner className="m-6" />
        ) : !data?.length ? (
          <Empty icon={<ListChecks className="size-6" />} title="No jobs yet" />
        ) : (
          <Table>
            <thead>
              <tr>
                <Th className="w-16">#</Th>
                <Th>Job</Th>
                <Th>Status</Th>
                <Th>Started</Th>
                <Th>Finished</Th>
              </tr>
            </thead>
            <tbody>
              {data.map((j) => (
                <tr key={j.id} className="hover:bg-surface-2/60">
                  <Td className="mono text-fg-subtle">{j.id}</Td>
                  <Td>
                    <Link to="/jobs/$id" params={{ id: String(j.id) }} className="hover:text-accent">
                      {j.title}
                    </Link>
                    <p className="mono text-[11.5px] text-fg-subtle">{j.kind}</p>
                  </Td>
                  <Td>
                    <Badge tone={jobTone(j.status)}>{jobStatusLabel[j.status] ?? j.status}</Badge>
                  </Td>
                  <Td className="text-fg-muted">{fmtTime(j.started_at)}</Td>
                  <Td className="text-fg-muted">{fmtTime(j.finished_at)}</Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
    </Page>
  )
}

export function JobPage() {
  const { id } = useParams({ strict: false }) as { id: string }
  const job = useJob(Number(id))
  const j = job.data
  return (
    <Page>
      <PageHeader icon={<ListChecks className="size-4.5" />} title={j ? j.title : `Job ${id}`} description={j ? <span className="mono">{j.kind} · #{j.id}</span> : undefined} actions={j && <Badge tone={jobTone(j.status)}>{jobStatusLabel[j.status] ?? j.status}</Badge>} />
      <ErrorBox error={job.error} className="mb-4" />
      {j && (
        <div className="grid gap-4 lg:grid-cols-[1.4fr_1fr]">
          <Card>
            <CardHeader title="Steps" description={`${fmtTime(j.started_at)} → ${fmtTime(j.finished_at)}`} />
            <div className="p-3">
              <JobSteps job={j} />
              {j.error && <ErrorBox error={j.error} className="mt-3" />}
            </div>
          </Card>
          <Card>
            <CardHeader title="Input and result" />
            <pre className="mono max-h-[60vh] overflow-auto px-4 py-3 text-[12px] text-fg-muted">{JSON.stringify({ input: j.input, result: j.result }, null, 2)}</pre>
          </Card>
        </div>
      )}
    </Page>
  )
}
