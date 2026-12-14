import { useState } from 'react'
import { createFileRoute, redirect } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '@/lib/api'
import { authStatusQuery } from '@/lib/queries'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Field, FieldLabel, FieldSeparator } from '@/components/ui/field'
import { Spinner } from '@/components/ui/spinner'

type Search = { next?: string }

export const Route = createFileRoute('/login')({
  validateSearch: (s: Record<string, unknown>): Search => (typeof s.next === 'string' ? { next: s.next } : {}),
  beforeLoad: async ({ context }) => {
    const status = await context.queryClient.fetchQuery(authStatusQuery)
    if (status.mode === 'single' || status.authenticated) throw redirect({ to: '/' })
  },
  component: Login,
})

/**
 * Only this origin: never bounce to another site after sign-in. Parsing with URL catches what prefix checks
 * miss ("/\\evil.com", "/.//evil.com", control characters), since it resolves exactly as the browser would.
 */
function safeNext(next?: string) {
  if (!next) return '/'
  try {
    const url = new URL(next, window.location.origin)
    // The resolved absolute href, never a path string the browser would parse again ("/.//evil.com" → "//evil.com").
    return url.origin === window.location.origin ? url.href : '/'
  } catch {
    return '/'
  }
}

function Login() {
  const { next } = Route.useSearch()
  const { data: status } = useQuery(authStatusQuery)
  const qc = useQueryClient()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const login = useMutation({
    mutationFn: () => api.login(username.trim(), password),
    onSuccess: () => {
      qc.clear()
      // full load: every cached query belonged to nobody
      window.location.assign(safeNext(next))
    },
  })
  return (
    <div className="grid h-full place-items-center bg-sidebar">
      <Card className="w-80 gap-4">
        <CardHeader className="gap-1">
          <CardTitle><h1 className="text-lg tracking-tight">Sign in to Workbench</h1></CardTitle>
          <CardDescription>Accounts are created by your administrator.</CardDescription>
        </CardHeader>
        <CardContent>
          <form
            className="grid gap-4"
            onSubmit={(e) => {
              e.preventDefault()
              login.mutate()
            }}
          >
            <Field className="gap-1.5">
              <FieldLabel htmlFor="u">Username</FieldLabel>
              <Input id="u" autoFocus autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} />
            </Field>
            <Field className="gap-1.5">
              <FieldLabel htmlFor="p">Password</FieldLabel>
              <Input id="p" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
            </Field>
            {login.error && <Alert variant="destructive"><AlertDescription>{(login.error as Error).message}</AlertDescription></Alert>}
            <Button type="submit" disabled={!username.trim() || !password || login.isPending}>
              {login.isPending && <Spinner />} Sign in
            </Button>
            {status?.oidc && (
              <>
                <FieldSeparator className="my-0 text-xs *:data-[slot=field-separator-content]:bg-card">or</FieldSeparator>
                <Button type="button" variant="outline" onClick={() => window.location.assign('/api/auth/oidc/login')}>
                  Sign in with your organization
                </Button>
              </>
            )}
          </form>
        </CardContent>
      </Card>
    </div>
  )
}
