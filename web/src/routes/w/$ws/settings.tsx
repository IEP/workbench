import { useState } from 'react'
import { createFileRoute } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { BellIcon, SendIcon, Trash2Icon, UserPlusIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type CheckWebhook, type Member, type Role } from '@/lib/api'
import { checkWebhookQuery, membersQuery, workspaceUsageQuery } from '@/lib/queries'
import { ago, cn, formatBytes } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import { Badge } from '@/components/ui/badge'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter,
  AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Spinner } from '@/components/ui/spinner'

export const Route = createFileRoute('/w/$ws/settings')({ component: Settings })

const ROLES: { role: Role; hint: string }[] = [
  { role: 'viewer', hint: 'Browse and query; no changes' },
  { role: 'editor', hint: 'Import, edit notebooks and analyses' },
  { role: 'owner', hint: 'Also manage members and the workspace' },
]

function Settings() {
  const { workspace, session } = Route.useRouteContext()
  const wsId = workspace.id
  const owner = workspace.role === 'owner'
  const qc = useQueryClient()
  const { data: members = [] } = useQuery(membersQuery(wsId))
  const [name, setName] = useState(workspace.name)
  const [username, setUsername] = useState('')
  const [role, setRole] = useState<Role>('editor')
  const [deleting, setDeleting] = useState(false)
  const [removing, setRemoving] = useState<Member | null>(null)
  const onError = (e: unknown) => toast.error((e as Error).message)
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['members', wsId] })
    void qc.invalidateQueries({ queryKey: ['session'] })
  }

  const rename = useMutation({ mutationFn: () => api.renameWorkspace(wsId, name.trim()), onSuccess: () => { refresh(); toast.success('Renamed') }, onError })
  const add = useMutation({
    mutationFn: () => api.addMember(wsId, username.trim(), role),
    onSuccess: (m) => { refresh(); setUsername(''); toast.success(`Added ${m.username} as ${m.role}`) },
    onError,
  })
  const setMemberRole = useMutation({ mutationFn: (v: { userId: number; role: Role }) => api.setMemberRole(wsId, v.userId, v.role), onSuccess: refresh, onError })
  const remove = useMutation({
    mutationFn: (userId: number) => api.removeMember(wsId, userId),
    onSuccess: (_, userId) => {
      if (userId === session.user.id) window.location.assign('/')
      else {
        refresh()
        setRemoving(null)
      }
    },
    onError,
  })

  return (
    <div className="mx-auto grid max-w-3xl gap-10 px-8 py-10">
      <section className="grid gap-3">
        <h1 className="text-2xl font-semibold tracking-tight">Workspace settings</h1>
        <div className="flex items-end gap-2">
          <Field className="flex-1 gap-1.5">
            <FieldLabel htmlFor="ws-name">Name</FieldLabel>
            <Input id="ws-name" value={name} onChange={(e) => setName(e.target.value)} disabled={!owner} />
          </Field>
          {owner && <Button variant="outline" onClick={() => rename.mutate()} disabled={!name.trim() || name.trim() === workspace.name}>Save</Button>}
        </div>
      </section>

      <section className="grid gap-3">
        <h2 className="text-lg font-semibold">Members</h2>
        {session.mode === 'single' && <p className="text-sm text-muted-foreground">Single-user mode: there are no other accounts.</p>}
        <div className="divide-y rounded-md border">
          {members.map((m) => (
            <div key={m.userId} className="flex items-center gap-3 px-3 py-2 text-sm">
              <div className="min-w-0 flex-1">
                <div className="truncate font-medium">{m.displayName}</div>
                <div className="font-mono text-xs text-muted-foreground">{m.username}{m.userId === session.user.id && ' (you)'}</div>
              </div>
              {owner ? (
                <Select value={m.role} onValueChange={(r) => setMemberRole.mutate({ userId: m.userId, role: r as Role })}>
                  <SelectTrigger size="sm" className="w-28"><SelectValue /></SelectTrigger>
                  <SelectContent>{ROLES.map((r) => <SelectItem key={r.role} value={r.role}>{r.role}</SelectItem>)}</SelectContent>
                </Select>
              ) : (
                <Badge variant="outline">{m.role}</Badge>
              )}
              {(owner || m.userId === session.user.id) && (
                <Button variant="ghost" size="xs" onClick={() => setRemoving(m)}>
                  {m.userId === session.user.id ? 'Leave' : 'Remove'}
                </Button>
              )}
            </div>
          ))}
        </div>
        {owner && session.mode === 'multi' && (
          <div className="flex items-end gap-2">
            <Field className="flex-1 gap-1.5">
              <FieldLabel htmlFor="member-username">Add by username</FieldLabel>
              <Input id="member-username" value={username} onChange={(e) => setUsername(e.target.value)} placeholder="username" className="font-mono" onKeyDown={(e) => e.key === 'Enter' && username.trim() && add.mutate()} />
            </Field>
            <Select value={role} onValueChange={(r) => setRole(r as Role)}>
              <SelectTrigger className="w-56" aria-label="Role"><SelectValue /></SelectTrigger>
              <SelectContent>
                {ROLES.map((r) => (
                  <SelectItem key={r.role} value={r.role}>
                    <span className="font-medium">{r.role}</span> <span className="text-xs text-muted-foreground">· {r.hint}</span>
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button onClick={() => add.mutate()} disabled={!username.trim() || add.isPending}><UserPlusIcon /> Add</Button>
          </div>
        )}
      </section>

      {owner && <CheckAlerts wsId={wsId} />}

      <Storage wsId={wsId} />

      <AlertDialog open={!!removing} onOpenChange={(o) => !o && setRemoving(null)}>
        <AlertDialogContent className="data-[size=default]:sm:max-w-sm">
          <AlertDialogHeader>
            <AlertDialogTitle>
              {removing?.userId === session.user.id ? `Leave ${workspace.name}?` : `Remove ${removing?.username} from ${workspace.name}?`}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {removing?.userId === session.user.id
                ? 'You lose access to it until an owner adds you back.'
                : 'They lose access to it until an owner adds them back.'}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={remove.isPending}
              onClick={(e) => {
                e.preventDefault()
                if (removing) remove.mutate(removing.userId)
              }}
            >
              {remove.isPending && <Spinner />} {removing?.userId === session.user.id ? 'Leave' : 'Remove'}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {owner && (
        <section className="grid gap-3 rounded-md border border-destructive/40 p-4">
          <h2 className="font-semibold text-destructive">Delete workspace</h2>
          <p className="text-sm text-muted-foreground">Drops every table, analysis, notebook and connection in it. This can't be undone.</p>
          <div><Button variant="destructive" onClick={() => setDeleting(true)}><Trash2Icon /> Delete workspace</Button></div>
          <DeleteWorkspace wsId={wsId} name={workspace.name} open={deleting} onOpenChange={setDeleting} />
        </section>
      )}
    </div>
  )
}

const PARTS = [
  { key: 'databaseBytes', label: 'Database', hint: 'Tables, analyses and their history', className: 'bg-run' },
  { key: 'filesBytes', label: 'Files', hint: 'Uploads, imports in progress, exports', className: 'bg-sky-500' },
  { key: 'tempBytes', label: 'Temporary', hint: 'Spilled by running queries', className: 'bg-amber-500' },
  { key: 'otherBytes', label: 'Other', hint: '', className: 'bg-muted-foreground/50' },
] as const

/** Disk use by part, as one bar, and the memory the database holds while it's open. */
function Storage({ wsId }: { wsId: number }) {
  const { data: u, isPending } = useQuery(workspaceUsageQuery(wsId))
  return (
    <section className="grid gap-3">
      <div className="flex items-baseline gap-2">
        <h2 className="text-lg font-semibold">Storage</h2>
        {u && <span className="text-sm text-muted-foreground tabular">{formatBytes(u.totalBytes)} on disk</span>}
      </div>
      {isPending && <Spinner />}
      {u && (
        <>
          <div className="flex h-2.5 overflow-hidden rounded-full bg-muted" aria-hidden>
            {u.totalBytes > 0 && PARTS.map((p) => u[p.key] > 0 && (
              <div key={p.key} className={cn('h-full', p.className)} style={{ width: `${(u[p.key] / u.totalBytes) * 100}%` }} title={`${p.label}: ${formatBytes(u[p.key])}`} />
            ))}
          </div>
          <dl className="grid grid-cols-2 gap-x-6 gap-y-2 text-sm sm:grid-cols-4">
            {PARTS.map((p) => (
              <div key={p.key} className="grid gap-0.5">
                <dt className="flex items-center gap-1.5 text-muted-foreground"><span className={cn('size-2 rounded-full', p.className)} />{p.label}</dt>
                <dd className="font-medium tabular" title={p.hint || undefined}>{formatBytes(u[p.key])}</dd>
              </div>
            ))}
          </dl>
          <p className="text-sm text-muted-foreground">
            {u.memoryBytes == null
              ? `The database isn't open now, so it holds no memory. It may use up to ${formatBytes(u.memoryLimitBytes)} while open.`
              : `The database holds ${formatBytes(u.memoryBytes)} of memory now, of at most ${formatBytes(u.memoryLimitBytes)}.`}
          </p>
        </>
      )}
    </section>
  )
}

/** Owners: where check alerts are POSTed. Others can't read it, so it isn't mounted for them. */
function CheckAlerts({ wsId }: { wsId: number }) {
  const { data: webhook, isPending, error } = useQuery(checkWebhookQuery(wsId))
  return (
    <section className="grid gap-3">
      <div className="flex items-baseline gap-2">
        <h2 className="text-lg font-semibold">Check alerts</h2>
        <span className="text-sm text-muted-foreground">Email alerts aren’t available.</span>
      </div>
      <p className="text-sm text-muted-foreground">
        When a data check starts failing or passes again, the workbench POSTs JSON to this address: the event, the workspace,
        and the checks whose outcome changed. With a secret, each request carries{' '}
        <code className="font-mono text-xs text-foreground/80">X-Workbench-Signature: sha256=&lt;hex HMAC-SHA256 of the body&gt;</code>.
      </p>
      {isPending ? <Spinner /> : error ? (
        <p className="text-sm text-destructive">{(error as Error).message}</p>
      ) : (
        // Starts again from what's stored after each save.
        <WebhookForm key={webhook?.updatedAt ?? 'none'} wsId={wsId} webhook={webhook ?? null} />
      )}
    </section>
  )
}

type SecretMode = 'keep' | 'replace' | 'remove'

function WebhookForm({ wsId, webhook }: { wsId: number; webhook: CheckWebhook | null }) {
  const qc = useQueryClient()
  const [url, setUrl] = useState(webhook?.url ?? '')
  const [mode, setMode] = useState<SecretMode>('keep')
  const [secret, setSecret] = useState('')
  const hasSecret = !!webhook?.hasSecret
  // Unset keeps the stored secret, '' removes it.
  const sentSecret = hasSecret ? (mode === 'replace' ? secret : mode === 'remove' ? '' : undefined) : secret || undefined
  const dirty = url.trim() !== (webhook?.url ?? '') || sentSecret !== undefined
  const invalidate = () => void qc.invalidateQueries({ queryKey: ['check-webhook', wsId] })
  const onError = (e: unknown) => {
    invalidate()
    toast.error((e as Error).message)
  }
  const save = useMutation({
    mutationFn: () => api.setCheckWebhook(wsId, url.trim(), sentSecret),
    onSuccess: (w) => {
      invalidate()
      toast.success(w ? 'Saved the webhook' : 'Removed the webhook')
    },
    onError,
  })
  const remove = useMutation({
    mutationFn: () => api.setCheckWebhook(wsId, ''),
    onSuccess: () => {
      invalidate()
      toast.success('Removed the webhook')
    },
    onError,
  })
  const test = useMutation({
    mutationFn: () => api.testCheckWebhook(wsId),
    onSuccess: (w) => {
      invalidate()
      if (delivered(w)) toast.success(`Test delivered: HTTP ${w.deliveryStatus}`)
      else toast.error(`Test failed: ${w.deliveryError ?? `HTTP ${w.deliveryStatus}`}`)
    },
    onError,
  })
  const busy = save.isPending || remove.isPending || test.isPending
  return (
    <div className="grid gap-3 rounded-md border p-4">
      <Field className="gap-1.5">
        <FieldLabel htmlFor="webhook-url">Webhook URL</FieldLabel>
        <Input id="webhook-url" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://hooks.example.com/workbench" className="font-mono" />
      </Field>
      <Field className="gap-1.5">
        <FieldLabel htmlFor="webhook-secret">Signing secret</FieldLabel>
        {hasSecret && (
          <Select value={mode} onValueChange={(v) => setMode(v as SecretMode)}>
            <SelectTrigger className="w-full" aria-label="Secret"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="keep">A secret is set: keep it</SelectItem>
              <SelectItem value="replace">Replace it</SelectItem>
              <SelectItem value="remove">Remove it: send unsigned requests</SelectItem>
            </SelectContent>
          </Select>
        )}
        {(!hasSecret || mode === 'replace') && (
          <Input
            id="webhook-secret"
            type="password"
            autoComplete="new-password"
            value={secret}
            onChange={(e) => setSecret(e.target.value)}
            placeholder={hasSecret ? 'New secret' : 'Optional'}
            className="font-mono"
          />
        )}
        <FieldDescription>Write-only: it can be replaced or removed, not read back.</FieldDescription>
      </Field>
      <div className="flex flex-wrap items-center gap-2">
        <Button onClick={() => save.mutate()} disabled={!dirty || busy || (!webhook && !url.trim()) || (hasSecret && mode === 'replace' && !secret)}>
          {save.isPending && <Spinner />} Save
        </Button>
        {webhook && (
          <>
            <Button variant="outline" onClick={() => test.mutate()} disabled={dirty || busy} title={dirty ? 'Save first: the test goes to the saved address' : undefined}>
              {test.isPending ? <Spinner /> : <SendIcon />} Send test
            </Button>
            <Button variant="ghost" onClick={() => remove.mutate()} disabled={busy}>
              {remove.isPending ? <Spinner /> : <Trash2Icon />} Remove
            </Button>
          </>
        )}
      </div>
      {webhook && <LastDelivery webhook={webhook} />}
    </div>
  )
}

const delivered = (w: CheckWebhook) => !w.deliveryError && w.deliveryStatus != null && w.deliveryStatus >= 200 && w.deliveryStatus < 300

function LastDelivery({ webhook: w }: { webhook: CheckWebhook }) {
  if (!w.deliveredAt) return <p className="flex items-center gap-1.5 text-xs text-muted-foreground"><BellIcon className="size-3" /> Nothing delivered yet.</p>
  const ok = delivered(w)
  return (
    <p className={cn('flex flex-wrap items-center gap-1.5 text-xs', ok ? 'text-muted-foreground' : 'text-destructive')}>
      <BellIcon className="size-3" />
      <span>
        Last delivery <span title={new Date(w.deliveredAt).toLocaleString()}>{ago(w.deliveredAt)}</span>
        {w.deliveryStatus != null && `: HTTP ${w.deliveryStatus}`}
        {w.deliveryError && `: ${w.deliveryError}`}
      </span>
    </p>
  )
}

function DeleteWorkspace({ wsId, name, open, onOpenChange }: { wsId: number; name: string; open: boolean; onOpenChange: (o: boolean) => void }) {
  const [typed, setTyped] = useState('')
  const del = useMutation({
    mutationFn: () => api.deleteWorkspace(wsId),
    onSuccess: () => window.location.assign('/'),
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent className="data-[size=default]:sm:max-w-md">
        <AlertDialogHeader>
          <AlertDialogTitle>Delete {name}?</AlertDialogTitle>
          <AlertDialogDescription>Type the workspace name to confirm. All of its tables, notebooks and data are deleted.</AlertDialogDescription>
        </AlertDialogHeader>
        <Input value={typed} onChange={(e) => setTyped(e.target.value)} placeholder={name} aria-label="Workspace name" />
        <AlertDialogFooter>
          <AlertDialogCancel variant="ghost">Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={typed !== name || del.isPending}
            onClick={(e) => {
              e.preventDefault()
              del.mutate()
            }}
          >
            {del.isPending && <Spinner />} Delete forever
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
