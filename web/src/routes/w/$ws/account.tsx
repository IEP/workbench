import { useState } from 'react'
import { createFileRoute } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CopyIcon, KeyRoundIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type ApiToken, type Workspace } from '@/lib/api'
import { tokensQuery } from '@/lib/queries'
import { Badge } from '@/components/ui/badge'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { ago } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Field, FieldError, FieldLabel } from '@/components/ui/field'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter,
  AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { ProviderKeys } from '@/components/assistant/provider-keys'

export const Route = createFileRoute('/w/$ws/account')({ component: Account })

function Account() {
  const { session } = Route.useRouteContext()
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [again, setAgain] = useState('')
  const change = useMutation({
    mutationFn: () => api.changePassword(current, next),
    onSuccess: () => {
      toast.success('Password changed. Your other sessions were signed out.')
      setCurrent('')
      setNext('')
      setAgain('')
    },
    onError: (e) => toast.error((e as Error).message),
  })
  if (session.mode === 'single') {
    return (
      <div className="mx-auto grid max-w-2xl gap-12 px-8 py-10">
        <p className="text-sm text-muted-foreground">
          Single-user mode has no accounts, passwords or tokens: the API is open on this machine.
        </p>
        <ProviderKeys />
      </div>
    )
  }
  return (
    <div className="mx-auto grid max-w-2xl gap-12 px-8 py-10">
    <div className="grid max-w-sm gap-4">
      <h1 className="text-2xl font-semibold tracking-tight">Your account</h1>
      <p className="text-sm text-muted-foreground">Signed in as <span className="font-mono">{session.user.username}</span>.</p>
      <Field className="gap-1.5">
        <FieldLabel htmlFor="pw-current">Current password</FieldLabel>
        <Input id="pw-current" type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} />
      </Field>
      <Field className="gap-1.5">
        <FieldLabel htmlFor="pw-next">New password (10+ characters)</FieldLabel>
        <Input id="pw-next" type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />
      </Field>
      <Field className="gap-1.5" data-invalid={!!again && next !== again}>
        <FieldLabel htmlFor="pw-again">New password again</FieldLabel>
        <Input id="pw-again" type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} aria-invalid={!!again && next !== again} />
        {again && next !== again && <FieldError>The new passwords don't match</FieldError>}
      </Field>
      <Button onClick={() => change.mutate()} disabled={!current || next.length < 10 || next !== again || change.isPending}>Change password</Button>
    </div>
    <Tokens workspaces={session.workspaces} />
    <ProviderKeys />
    </div>
  )
}

const SCOPES: { scope: ApiToken['scope']; hint: string }[] = [
  { scope: 'read', hint: 'Query and browse, as a viewer' },
  { scope: 'write', hint: 'Also import and edit, as an editor' },
  { scope: 'admin', hint: 'Everything you can do, incl. members' },
]

function Tokens({ workspaces }: { workspaces: Workspace[] }) {
  const qc = useQueryClient()
  const { data: tokens = [] } = useQuery(tokensQuery)
  const [name, setName] = useState('')
  const [scope, setScope] = useState<ApiToken['scope']>('read')
  const [ws, setWs] = useState('all')
  const [days, setDays] = useState('90')
  const [created, setCreated] = useState<string | null>(null)
  const [revoking, setRevoking] = useState<ApiToken | null>(null)
  const refresh = () => void qc.invalidateQueries({ queryKey: ['tokens'] })
  const create = useMutation({
    mutationFn: () => api.createToken({
      name: name.trim(),
      scope,
      workspaceId: ws === 'all' ? undefined : Number(ws),
      expiresInDays: days === 'never' ? undefined : Number(days),
    }),
    onSuccess: (r) => { setCreated(r.token); setName(''); refresh() },
    onError: (e) => toast.error((e as Error).message),
  })
  const revoke = useMutation({
    mutationFn: (id: number) => api.revokeToken(id),
    onSuccess: () => { refresh(); setRevoking(null) },
    onError: (e) => toast.error((e as Error).message),
  })
  const wsName = (id: number | null) => (id == null ? 'all workspaces' : workspaces.find((w) => w.id === id)?.name ?? `workspace ${id}`)
  return (
    <section className="grid gap-4">
      <div>
        <h2 className="text-lg font-semibold">Access tokens</h2>
        <p className="text-sm text-muted-foreground">
          For scripts, the CLI and other API clients: send <code className="font-mono">Authorization: Bearer wbk_…</code>.
          A token can never do more than you can. Changing your own password keeps tokens; an administrator's reset revokes them.
        </p>
      </div>
      {created && (
        <Alert className="border-run/50 bg-run/10">
          <AlertTitle>Copy your new token now: it won't be shown again.</AlertTitle>
          <AlertDescription className="justify-items-stretch gap-2">
            <div className="flex gap-2">
              <Input readOnly value={created} className="font-mono text-xs md:text-xs" onFocus={(e) => e.target.select()} aria-label="New token" />
              <Button variant="outline" onClick={() => { void navigator.clipboard.writeText(created); toast.success('Copied') }}><CopyIcon /> Copy</Button>
            </div>
            <Button variant="link" size="xs" className="justify-self-start px-0 text-muted-foreground underline" onClick={() => setCreated(null)}>Done</Button>
          </AlertDescription>
        </Alert>
      )}
      <div className="divide-y rounded-md border">
        {tokens.map((t) => (
          <div key={t.id} className="flex items-center gap-3 px-3 py-2 text-sm">
            <div className="min-w-0 flex-1">
              <div className="truncate font-medium">{t.name}</div>
              <div className="text-xs text-muted-foreground">
                {wsName(t.workspaceId)} · created {ago(t.createdAt)} · {t.lastUsedAt ? `used ${ago(t.lastUsedAt)}` : 'never used'}
                {t.expiresAt && ` · expires ${new Date(t.expiresAt).toLocaleDateString()}`}
              </div>
            </div>
            <Badge variant="outline">{t.scope}</Badge>
            <Button variant="ghost" size="xs" onClick={() => setRevoking(t)}>Revoke</Button>
          </div>
        ))}
        {!tokens.length && <div className="px-3 py-3 text-sm text-muted-foreground">No tokens yet.</div>}
      </div>
      <div className="grid grid-cols-[1fr_9rem_10rem_8rem_auto] items-end gap-2">
        <Field className="gap-1.5">
          <FieldLabel htmlFor="token-name">Name</FieldLabel>
          <Input id="token-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="nightly export" />
        </Field>
        <Field className="gap-1.5">
          <FieldLabel htmlFor="token-scope">Scope</FieldLabel>
          <Select value={scope} onValueChange={(v) => setScope(v as ApiToken['scope'])}>
            <SelectTrigger id="token-scope" className="w-full"><SelectValue /></SelectTrigger>
            <SelectContent>{SCOPES.map((o) => <SelectItem key={o.scope} value={o.scope}>{o.scope} <span className="text-xs text-muted-foreground">· {o.hint}</span></SelectItem>)}</SelectContent>
          </Select>
        </Field>
        <Field className="gap-1.5">
          <FieldLabel htmlFor="token-workspace">Workspace</FieldLabel>
          <Select value={ws} onValueChange={setWs}>
            <SelectTrigger id="token-workspace" className="w-full"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="all">All of mine</SelectItem>
              {workspaces.map((w) => <SelectItem key={w.id} value={String(w.id)}>{w.name}</SelectItem>)}
            </SelectContent>
          </Select>
        </Field>
        <Field className="gap-1.5">
          <FieldLabel htmlFor="token-expires">Expires</FieldLabel>
          <Select value={days} onValueChange={setDays}>
            <SelectTrigger id="token-expires" className="w-full"><SelectValue /></SelectTrigger>
            <SelectContent>
              {['7', '30', '90', '365'].map((d) => <SelectItem key={d} value={d}>in {d} days</SelectItem>)}
              <SelectItem value="never">never</SelectItem>
            </SelectContent>
          </Select>
        </Field>
        <Button onClick={() => create.mutate()} disabled={!name.trim() || create.isPending}><KeyRoundIcon /> Create</Button>
      </div>
      <AlertDialog open={!!revoking} onOpenChange={(o) => !o && setRevoking(null)}>
        <AlertDialogContent className="data-[size=default]:sm:max-w-sm">
          <AlertDialogHeader>
            <AlertDialogTitle>Revoke {revoking?.name}?</AlertDialogTitle>
            <AlertDialogDescription>Scripts and clients using it stop working at once. This can't be undone.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={revoke.isPending}
              onClick={(e) => {
                e.preventDefault()
                if (revoking) revoke.mutate(revoking.id)
              }}
            >
              Revoke token
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  )
}
