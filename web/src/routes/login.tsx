import { useState, type FormEvent, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { api, ApiError, setCsrf, unwrap } from '@/lib/api'
import { meKey } from '@/lib/auth'
import { Button, ErrorBox, Field, Input } from '@/components/ui'

export function AuthFrame({ title, subtitle, children }: { title: string; subtitle?: ReactNode; children: ReactNode }) {
  return (
    <div className="grid min-h-full place-items-center bg-bg px-4 py-10">
      <div className="w-full max-w-[380px]">
        <div className="mb-7 flex items-center gap-3">
          <img src="/favicon.svg" alt="" className="size-9" />
          <div>
            <p className="text-[17px] font-semibold tracking-tight">EasyIMS</p>
            <p className="text-[12px] text-fg-subtle">IMS for VoLTE and VoNR</p>
          </div>
        </div>
        <div className="panel p-6">
          <h1 className="text-[16px] font-semibold">{title}</h1>
          {subtitle && <p className="mt-1 text-[12.5px] text-fg-muted">{subtitle}</p>}
          <div className="mt-5">{children}</div>
        </div>
      </div>
    </div>
  )
}

export function LoginPage() {
  const qc = useQueryClient()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [needCode, setNeedCode] = useState(false)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      const me = await unwrap(api.POST('/auth/login', { body: { username, password, code: needCode ? code : undefined } }))
      setCsrf(me.csrf_token)
      qc.setQueryData(meKey, me)
      const next = new URLSearchParams(location.search).get('next')
      window.location.assign(next && next.startsWith('/') && !next.startsWith('//') ? next : '/')
    } catch (err) {
      if (err instanceof ApiError && err.detail.startsWith('mfa_required')) {
        setNeedCode(true)
        setError(undefined)
      } else {
        setError(err instanceof Error ? err.message : String(err))
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <AuthFrame title="Sign in" subtitle="Use your EasyIMS administrator account.">
      <form onSubmit={submit} className="space-y-4">
        <Field label="Username">
          <Input autoFocus autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required />
        </Field>
        <Field label="Password">
          <Input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
        </Field>
        {needCode && (
          <Field label="One-time code" hint="From your authenticator app.">
            <Input
              autoFocus
              inputMode="numeric"
              autoComplete="one-time-code"
              value={code}
              onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))}
              maxLength={8}
              className="mono tracking-[0.3em]"
              required
            />
          </Field>
        )}
        <ErrorBox error={error} />
        <Button type="submit" variant="primary" className="w-full" loading={busy}>
          Sign in
        </Button>
      </form>
    </AuthFrame>
  )
}
