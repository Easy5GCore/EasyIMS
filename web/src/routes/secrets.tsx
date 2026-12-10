import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { KeyRound, Lock } from 'lucide-react'
import { api, unwrap } from '@/lib/api'
import { useCan } from '@/lib/auth'
import { fmtRelative } from '@/lib/utils'
import { Page } from '@/components/layout/AppShell'
import { Button, Callout, Card, Dialog, Empty, ErrorBox, Field, Input, PageHeader, Spinner, Table, Td, Th } from '@/components/ui'

type SecretMeta = { name: string; description: string; updated_at: string }

export function SecretsPage() {
  const can = useCan()
  const qc = useQueryClient()
  const list = useQuery({ queryKey: ['secrets'], queryFn: async () => (await unwrap(api.GET('/secrets'))) as SecretMeta[] })
  const [edit, setEdit] = useState<SecretMeta>()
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
  return (
    <Page>
      <PageHeader icon={<KeyRound className="size-4.5" />} title="Secrets" description="Passwords and keys found in configuration files, stored encrypted. Files show them as «secret:name» placeholders." />
      <Callout tone="info" className="mb-4">
        Values are never displayed or logged. A new value takes effect the next time a file that references it is applied.
      </Callout>
      <ErrorBox error={list.error} className="mb-4" />
      <Card>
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
                    {can('config.advanced') && (
                      <Button variant="ghost" size="sm" onClick={() => setEdit(s)}>
                        Change
                      </Button>
                    )}
                  </Td>
                </tr>
              ))}
            </tbody>
          </Table>
        )}
      </Card>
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
    </Page>
  )
}
