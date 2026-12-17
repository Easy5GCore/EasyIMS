import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { toast } from 'sonner'
import { KeyRound, Lock, RefreshCw, ShieldCheck } from 'lucide-react'
import { api, unwrap } from '@/lib/api'
import { useCan } from '@/lib/auth'
import { fmtRelative } from '@/lib/utils'
import { Page } from '@/components/layout/AppShell'
import { JobSteps, JobSummary, useJob } from '@/components/config/JobProgress'
import { Badge, Button, Callout, Card, CardHeader, Dialog, Empty, ErrorBox, Field, Input, PageHeader, Spinner, Table, Td, Th } from '@/components/ui'

type SecretMeta = { name: string; description: string; updated_at: string }
type Rotatable = {
  name: string
  title: string
  description: string
  kind: 'deploy' | 'smpp'
  copies: string[]
  files: string[]
  units: string[]
  database?: string
  impact: string[]
}
type ScrubReport = {
  rules_version: number
  ran_at: string
  dry_run: boolean
  trigger: string
  tables: { table: string; rows: number; changed: number; masked: number }[] | null
  rows_changed: number
  values_masked: number
  kept: number
  known_values: number
  audit_records: number
  settings_rows: number
  remaining: number
  current?: boolean
}

export function SecretsPage() {
  const can = useCan()
  const qc = useQueryClient()
  const list = useQuery({ queryKey: ['secrets'], queryFn: async () => (await unwrap(api.GET('/secrets'))) as SecretMeta[] })
  const rot = useQuery({ queryKey: ['secrets', 'rotatable'], queryFn: async () => (await unwrap(api.GET('/secrets/rotatable'))) as Rotatable[] })
  const [edit, setEdit] = useState<SecretMeta>()
  const [rotate, setRotate] = useState<Rotatable>()
  const [value, setValue] = useState('')
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT('/secrets/{name}', { params: { path: { name: edit!.name } }, body: { value } })),
    onSuccess: () => {
      toast.success('Secret updated. Apply the component that uses it to put the new value into effect.')
      setEdit(undefined)
      setValue('')
      qc.invalidateQueries({ queryKey: ['secrets'] })
    },
  })
  const byName = new Map((rot.data ?? []).map((r) => [r.name, r]))
  const copyOf = new Map((rot.data ?? []).flatMap((r) => r.copies.map((c) => [c, r.name] as const)))
  const canRotate = can('config.advanced') && can('config.write')
  return (
    <Page>
      <PageHeader icon={<KeyRound className="size-4.5" />} title="Secrets" description="Passwords and keys found in configuration files, stored encrypted. Files show them as «secret:name» placeholders." />
      <Callout tone="info" className="mb-4">
        Values are never displayed or logged. A changed value takes effect the next time a file that references it is applied; a rotated one is put into
        effect at once by a deployment that restarts only the services whose files change.
      </Callout>

      <Card className="mb-4">
        <CardHeader
          title="Generated secrets"
          description="Passwords and keys EasyIMS made for the deployed site. Rotate gives one a new random value and deploys it everywhere it is used."
        />
        <ErrorBox error={rot.error} className="m-3" />
        {rot.isLoading ? (
          <Spinner className="m-6" />
        ) : !rot.data?.length ? (
          <Empty icon={<Lock className="size-6" />} title="Nothing to rotate until the IMS is deployed" />
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Secret</Th>
                <Th>Used by</Th>
                <Th>Updated</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {rot.data.map((r) => {
                const meta = list.data?.find((m) => m.name === r.name)
                return (
                  <tr key={r.name}>
                    <Td>
                      <div className="font-medium">{r.title}</div>
                      <div className="mono text-[12px] text-fg-muted">{r.name}</div>
                      {r.description && <div className="text-[12.5px] text-fg-muted">{r.description}</div>}
                    </Td>
                    <Td className="text-[12.5px] text-fg-muted">
                      {r.kind === 'smpp' ? (
                        'The SMSC (set over its API)'
                      ) : (
                        <>
                          {r.files.length} file{r.files.length === 1 ? '' : 's'}, {r.units.length} service{r.units.length === 1 ? '' : 's'}
                          {r.database && <>, database account {r.database}</>}
                        </>
                      )}
                    </Td>
                    <Td className="text-fg-muted">{meta ? fmtRelative(meta.updated_at) : '—'}</Td>
                    <Td className="text-right">
                      {canRotate && (
                        <Button variant="secondary" size="sm" onClick={() => setRotate(r)}>
                          <RefreshCw className="size-3.5" /> Rotate
                        </Button>
                      )}
                    </Td>
                  </tr>
                )
              })}
            </tbody>
          </Table>
        )}
      </Card>

      <Card className="mb-4">
        <CardHeader title="All stored secrets" description="Everything in the secret store, by placeholder name." />
        <ErrorBox error={list.error} className="m-3" />
        {list.isLoading ? (
          <Spinner className="m-6" />
        ) : !list.data?.length ? (
          <Empty icon={<Lock className="size-6" />} title="No secrets stored yet" />
        ) : (
          <Table>
            <thead>
              <tr>
                <Th>Name</Th>
                <Th>Found in</Th>
                <Th>Updated</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {list.data.map((s) => (
                <tr key={s.name}>
                  <Td className="mono text-[12.5px]">{s.name}</Td>
                  <Td className="text-fg-muted">{s.description}</Td>
                  <Td className="text-fg-muted">{fmtRelative(s.updated_at)}</Td>
                  <Td className="text-right">
                    {copyOf.has(s.name) ? (
                      <span className="text-[12.5px] text-fg-muted">
                        follows <span className="mono">{copyOf.get(s.name)}</span>
                      </span>
                    ) : s.name.startsWith('logship.') ? (
                      <Link to="/logs" className="text-[12.5px] text-accent hover:underline">
                        Replace in Logs → Shipping
                      </Link>
                    ) : s.name.startsWith('network.routing.pending.') ? (
                      <span className="text-[12.5px] text-fg-muted">entered for a network change awaiting Keep</span>
                    ) : s.name.startsWith('network.routing.') ? (
                      <Link
                        to="/network"
                        search={{ tab: 'routing', rotate: s.name }}
                        className="text-[12.5px] text-accent hover:underline"
                      >
                        Rotate in Network → Dynamic routing
                      </Link>
                    ) : (
                      <div className="flex justify-end gap-1">
                        {canRotate && byName.has(s.name) && (
                          <Button variant="ghost" size="sm" onClick={() => setRotate(byName.get(s.name))}>
                            Rotate
                          </Button>
                        )}
                        {can('config.advanced') && !s.name.startsWith('open5gs.') && (
                          <Button variant="ghost" size="sm" onClick={() => setEdit(s)}>
                            Change
                          </Button>
                        )}
                      </div>
                    )}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>

      <HistoryScrubCard />

      {edit && (
        <Dialog
          open
          onOpenChange={(v) => !v && setEdit(undefined)}
          title="Change secret"
          description={<span className="mono">{edit.name}</span>}
          footer={
            <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={!value}>
              Save
            </Button>
          }
        >
          <Field label="New value">
            <Input type="password" value={value} onChange={(e) => setValue(e.target.value)} autoComplete="new-password" />
          </Field>
          <ErrorBox error={save.error} className="mt-3" />
        </Dialog>
      )}
      {rotate && <RotateDialog secret={rotate} onClose={() => setRotate(undefined)} />}
    </Page>
  )
}

function RotateDialog({ secret, onClose }: { secret: Rotatable; onClose: () => void }) {
  const qc = useQueryClient()
  const [jobId, setJobId] = useState<number>()
  const go = useMutation({
    mutationFn: () => unwrap(api.POST('/secrets/{name}/rotate', { params: { path: { name: secret.name } } })),
    onSuccess: (r) => {
      qc.invalidateQueries({ queryKey: ['secrets'] })
      if (r.job_id) setJobId(r.job_id)
      else {
        toast.success(`${secret.title}: ${r.message}`)
        onClose()
      }
    },
  })
  const job = useJob(jobId)
  const done = !!job.data?.finished_at
  useEffect(() => {
    if (!done || !job.data) return
    qc.invalidateQueries({ queryKey: ['secrets'] })
    if (job.data.status === 'succeeded') toast.success(`${secret.title} rotated`)
    else toast.error(`${secret.title}: rotation ${job.data.status.replace('_', ' ')}`, { description: job.data.error })
  }, [done, job.data, qc, secret.title])
  return (
    <Dialog
      open
      wide
      onOpenChange={(v) => !v && !go.isPending && (!jobId || done) && onClose()}
      title={jobId ? `Rotating ${secret.title}` : `Rotate ${secret.title}?`}
      description={<span className="mono">{secret.name}</span>}
      footer={
        jobId ? (
          <Button variant={done ? 'primary' : 'secondary'} onClick={onClose} disabled={!done}>
            {done ? 'Close' : 'Working…'}
          </Button>
        ) : (
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button variant="primary" onClick={() => go.mutate()} loading={go.isPending}>
              <RefreshCw className="size-3.5" /> Rotate now
            </Button>
          </>
        )
      }
    >
      {jobId ? (
        job.data ? (
          <>
            <div className="mb-3 flex items-center justify-between gap-3">
              <JobSummary job={job.data} />
              <Link to="/jobs/$id" params={{ id: String(job.data.id) }} className="text-[12.5px] text-accent hover:underline" onClick={onClose}>
                Full log and file diffs
              </Link>
            </div>
            <JobSteps job={job.data} />
            {job.data.error && <ErrorBox error={job.data.error} className="mt-3" />}
          </>
        ) : (
          <Spinner />
        )
      ) : (
        <div className="space-y-3 text-[13px]">
          <p>
            A new random value replaces the current one in the secret store; the old value is not kept.
            {secret.kind === 'deploy'
              ? ' The site in force is deployed again: the new value is set on its database account, written into every file that holds it, and only the services whose files change are restarted or reloaded. Your saved, undeployed settings stay as they are.'
              : ' The SMSC takes it over its API; nothing restarts.'}
          </p>
          {secret.kind === 'deploy' && (
            <dl className="grid grid-cols-[9rem_1fr] gap-x-3 gap-y-1.5">
              <dt className="text-fg-muted">Files</dt>
              <dd className="mono text-[12px]">{secret.files.join(', ')}</dd>
              <dt className="text-fg-muted">May restart</dt>
              <dd className="mono text-[12px]">{secret.units.join(', ') || '—'}</dd>
              {secret.database && (
                <>
                  <dt className="text-fg-muted">Database account</dt>
                  <dd className="mono text-[12px]">{secret.database}</dd>
                </>
              )}
              {secret.copies.length > 0 && (
                <>
                  <dt className="text-fg-muted">Copies updated</dt>
                  <dd className="mono text-[12px]">{secret.copies.join(', ')}</dd>
                </>
              )}
            </dl>
          )}
          {secret.impact.map((i) => (
            <Callout key={i} tone="warn">
              {i}
            </Callout>
          ))}
          <ErrorBox error={go.error} />
        </div>
      )}
    </Dialog>
  )
}

function HistoryScrubCard() {
  const can = useCan()
  const qc = useQueryClient()
  const st = useQuery({ queryKey: ['secrets', 'history-scrub'], queryFn: () => unwrap(api.GET('/secrets/history-scrub')) })
  const [check, setCheck] = useState<ScrubReport>()
  const run = useMutation({
    mutationFn: async (dry: boolean) => (await unwrap(api.POST('/secrets/history-scrub', { body: { dry_run: dry } }))) as ScrubReport,
    onSuccess: (r) => {
      if (r.dry_run) setCheck(r)
      else {
        setCheck(undefined)
        toast.success(`History re-masked: ${r.values_masked} value${r.values_masked === 1 ? '' : 's'} replaced`)
        qc.invalidateQueries({ queryKey: ['secrets'] })
      }
    },
  })
  const last = st.data?.last as ScrubReport | undefined
  return (
    <Card>
      <CardHeader
        title="History masking"
        description="Configuration history, deployed versions, drafts and job logs keep secrets only as placeholders. When the masking rules change, EasyIMS re-masks what was stored under the older rules at startup."
        actions={
          can('config.advanced') && (
            <div className="flex gap-2">
              <Button variant="ghost" size="sm" onClick={() => run.mutate(true)} loading={run.isPending && run.variables === true}>
                Check now
              </Button>
              <Button variant="secondary" size="sm" onClick={() => run.mutate(false)} loading={run.isPending && run.variables === false}>
                <ShieldCheck className="size-3.5" /> Re-mask now
              </Button>
            </div>
          )
        }
      />
      <div className="space-y-3 p-4 text-[13px]">
        <ErrorBox error={st.error || run.error} />
        {st.isLoading ? (
          <Spinner />
        ) : !last ? (
          <p className="text-fg-muted">Not run yet (rules version {st.data?.rules_version}).</p>
        ) : (
          <ScrubSummary r={last} label={`Last run ${fmtRelative(last.ran_at)} (${last.trigger}, rules version ${last.rules_version})`} />
        )}
        {check && <ScrubSummary r={check} label="Check (nothing changed)" />}
      </div>
    </Card>
  )
}

function ScrubSummary({ r, label }: { r: ScrubReport; label: string }) {
  const stats: [string, number, string][] = [
    [r.dry_run ? 'Values to mask' : 'Values masked', r.values_masked, 'Secret values replaced by placeholders'],
    ['Rows changed', r.rows_changed, 'History rows rewritten'],
    ['Kept in the store', r.kept, 'Values found under a newly recognised key that the store lacked, kept so restoring those versions still works'],
    ['Left in history', r.remaining, 'Known secret values still in the history after the run (should be 0)'],
    ['Audit records', r.audit_records, 'Audit records holding a known secret value: the audit log is append-only and is never changed'],
  ]
  return (
    <div>
      <div className="mb-2 flex items-center gap-2">
        <span className="font-medium">{label}</span>
        {r.current === false && <Badge tone="warn">older rules</Badge>}
      </div>
      <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
        {stats.map(([k, v, tip]) => (
          <div key={k} className="rounded-md border border-line px-3 py-2" title={tip}>
            <div className="text-[11.5px] text-fg-muted">{k}</div>
            <div className={`text-lg font-semibold ${k === 'Left in history' && v > 0 && !r.dry_run ? 'text-err' : ''}`}>{v}</div>
          </div>
        ))}
      </div>
      <p className="mt-2 text-[12px] text-fg-muted">
        {r.known_values} stored secret values searched for across {(r.tables ?? []).reduce((n, t) => n + t.rows, 0)} history rows.
      </p>
    </div>
  )
}
