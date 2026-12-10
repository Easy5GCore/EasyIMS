import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { ShieldCheck, User as UserIcon } from 'lucide-react'
import { api, unwrap } from '@/lib/api'
import { useMe } from '@/lib/auth'
import { Page } from '@/components/layout/AppShell'
import { Badge, Button, Card, CardHeader, ErrorBox, Field, Input, PageHeader } from '@/components/ui'

export function ProfilePage() {
  const qc = useQueryClient()
  const { data: me } = useMe()
  const user = useQuery({ queryKey: ['users', me?.id], queryFn: () => unwrap(api.GET('/users/{id}', { params: { path: { id: me!.id } } })), enabled: !!me && !!me.permissions?.includes('users.manage') })
  const [cur, setCur] = useState('')
  const [next, setNext] = useState('')
  const [again, setAgain] = useState('')
  const changePw = useMutation({
    mutationFn: () => unwrap(api.POST('/auth/password', { body: { current_password: cur, new_password: next } })),
    onSuccess: () => {
      toast.success('Password changed. Your other sessions were signed out.')
      setCur('')
      setNext('')
      setAgain('')
    },
  })

  const [enroll, setEnroll] = useState<{ secret: string; otpauth_url: string }>()
  const [code, setCode] = useState('')
  const [disablePw, setDisablePw] = useState('')
  const begin = useMutation({ mutationFn: () => unwrap(api.POST('/auth/totp/begin')), onSuccess: setEnroll })
  const confirm = useMutation({
    mutationFn: () => unwrap(api.POST('/auth/totp/confirm', { body: { secret: enroll!.secret, code } })),
    onSuccess: () => {
      toast.success('Two-factor authentication is on')
      setEnroll(undefined)
      setCode('')
      qc.invalidateQueries({ queryKey: ['users'] })
    },
  })
  const disable = useMutation({
    mutationFn: () => unwrap(api.POST('/auth/totp/disable', { body: { password: disablePw } })),
    onSuccess: () => {
      toast.success('Two-factor authentication is off')
      setDisablePw('')
      qc.invalidateQueries({ queryKey: ['users'] })
    },
  })
  const totpOn = user.data?.totp_enabled

  return (
    <Page>
      <PageHeader icon={<UserIcon className="size-4.5" />} title="Profile & security" description={me ? `Signed in as ${me.username}` : undefined} />
      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader title="Change password" description="Signs out your other sessions." />
          <form
            className="space-y-3 p-4"
            onSubmit={(e) => {
              e.preventDefault()
              changePw.mutate()
            }}
          >
            <Field label="Current password">
              <Input type="password" autoComplete="current-password" value={cur} onChange={(e) => setCur(e.target.value)} />
            </Field>
            <Field label="New password" hint="At least 12 characters.">
              <Input type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />
            </Field>
            <Field label="Repeat new password" error={again && again !== next ? "Doesn't match" : undefined}>
              <Input type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} />
            </Field>
            <ErrorBox error={changePw.error} />
            <Button type="submit" variant="primary" loading={changePw.isPending} disabled={!cur || next.length < 12 || next !== again}>
              Change password
            </Button>
          </form>
        </Card>

        <Card>
          <CardHeader
            title="Two-factor authentication"
            description="A one-time code from an authenticator app is required at sign-in."
            actions={user.data && (totpOn ? <Badge tone="ok"><ShieldCheck className="size-3" /> on</Badge> : <Badge>off</Badge>)}
          />
          <div className="space-y-3 p-4">
            {totpOn ? (
              <>
                <Field label="Confirm with your password to turn it off">
                  <Input type="password" value={disablePw} onChange={(e) => setDisablePw(e.target.value)} autoComplete="current-password" />
                </Field>
                <ErrorBox error={disable.error} />
                <Button variant="danger" onClick={() => disable.mutate()} loading={disable.isPending} disabled={!disablePw}>
                  Turn off two-factor
                </Button>
              </>
            ) : enroll ? (
              <>
                <p className="text-[12.5px] text-fg-muted">Add this account to your authenticator app with the key below (or the otpauth link), then enter the 6-digit code it shows.</p>
                <div className="rounded-md border border-line bg-bg px-3 py-2">
                  <p className="label-caps">Key</p>
                  <code className="mt-1 block select-all break-all text-[13px] tracking-wider text-fg">{enroll.secret.replace(/(.{4})/g, '$1 ').trim()}</code>
                  <p className="label-caps mt-2">Link</p>
                  <code className="mt-1 block select-all break-all text-[11.5px] text-fg-muted">{enroll.otpauth_url}</code>
                </div>
                <Field label="Code from the app">
                  <Input value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))} maxLength={8} inputMode="numeric" className="mono w-40 tracking-[0.3em]" />
                </Field>
                <ErrorBox error={confirm.error} />
                <div className="flex gap-2">
                  <Button variant="primary" onClick={() => confirm.mutate()} loading={confirm.isPending} disabled={code.length < 6}>
                    Turn on
                  </Button>
                  <Button variant="ghost" onClick={() => setEnroll(undefined)}>
                    Cancel
                  </Button>
                </div>
              </>
            ) : (
              <>
                <ErrorBox error={begin.error} />
                <Button variant="primary" onClick={() => begin.mutate()} loading={begin.isPending}>
                  Set up two-factor
                </Button>
              </>
            )}
          </div>
        </Card>
      </div>
    </Page>
  )
}
