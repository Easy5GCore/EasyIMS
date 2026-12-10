import { useState, type FormEvent, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, ApiError, setCsrf, unwrap } from "@/lib/api";
import { meKey } from "@/lib/auth";
import { Button, ErrorBox, Field, Input } from "@/components/ui";
import { Logo, ThemeToggle } from "@/components/layout/AppShell";

export function AuthFrame({
  title,
  subtitle,
  children,
}: {
  title: string;
  subtitle?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="flex min-h-full flex-col items-center justify-center px-4 py-10">
      <div className="absolute top-3 right-3">
        <ThemeToggle />
      </div>
      <div className="w-full max-w-sm">
        <div className="mb-6 flex justify-center">
          <Logo large />
        </div>
        <main className="rounded-xl border border-line bg-surface p-6 shadow-sm">
          <h1 className="text-lg font-semibold">{title}</h1>
          {subtitle && <p className="mt-1 text-sm text-fg-muted">{subtitle}</p>}
          <div className="mt-5">{children}</div>
        </main>
      </div>
    </div>
  );
}

export function LoginPage() {
  const qc = useQueryClient();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [needCode, setNeedCode] = useState(false);
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      const me = await unwrap(
        api.POST("/auth/login", {
          body: { username, password, code: needCode ? code : undefined },
        }),
      );
      setCsrf(me.csrf_token);
      qc.setQueryData(meKey, me);
      const next = new URLSearchParams(location.search).get("next");
      window.location.assign(
        next && next.startsWith("/") && !next.startsWith("//") ? next : "/",
      );
    } catch (err) {
      if (err instanceof ApiError && err.detail.startsWith("mfa_required")) {
        setNeedCode(true);
        setError(undefined);
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <AuthFrame
      title="Sign in"
      subtitle="Use your EasyIMS administrator account."
    >
      <form onSubmit={submit} className="flex flex-col gap-3.5">
        <Field label="Username">
          <Input
            autoFocus
            autoComplete="username"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            required
          />
        </Field>
        <Field label="Password">
          <Input
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
          />
        </Field>
        {needCode && (
          <Field label="One-time code" hint="From your authenticator app.">
            <Input
              autoFocus
              inputMode="numeric"
              autoComplete="one-time-code"
              value={code}
              onChange={(e) => setCode(e.target.value.replace(/\D/g, ""))}
              maxLength={8}
              className="mono tracking-[0.3em]"
              required
            />
          </Field>
        )}
        <ErrorBox error={error} />
        <Button
          type="submit"
          variant="primary"
          className="mt-1 w-full"
          loading={busy}
        >
          Sign in
        </Button>
      </form>
    </AuthFrame>
  );
}
