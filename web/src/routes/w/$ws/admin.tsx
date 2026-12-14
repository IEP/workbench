import { useState } from 'react'
import { createFileRoute } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Trash2Icon, UserPlusIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type AdminUser } from '@/lib/api'
import { adminUsersQuery } from '@/lib/queries'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Field, FieldLabel } from '@/components/ui/field'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from '@/components/ui/card'
import { Badge } from '@/components/ui/badge'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter,
  AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Spinner } from '@/components/ui/spinner'
import { ago } from '@/lib/utils'

export const Route = createFileRoute('/w/$ws/admin')({ component: Admin })

function Admin() {
  const { session } = Route.useRouteContext()
  const qc = useQueryClient()
  const { data: users = [], error } = useQuery({ ...adminUsersQuery, enabled: session.user.admin })
  const [form, setForm] = useState({ username: '', displayName: '', password: '', admin: false })
  const [resetting, setResetting] = useState<AdminUser | null>(null)
  const [deleting, setDeleting] = useState<AdminUser | null>(null)
  const refresh = () => void qc.invalidateQueries({ queryKey: ['admin-users'] })
  const onError = (e: unknown) => toast.error((e as Error).message)
  const create = useMutation({
    mutationFn: () => api.createUser({ ...form, username: form.username.trim() }),
    onSuccess: (u) => { refresh(); setForm({ username: '', displayName: '', password: '', admin: false }); toast.success(`Created ${u.username}`) },
    onError,
  })
  const update = useMutation({ mutationFn: (v: { id: number; p: Parameters<typeof api.updateUser>[1] }) => api.updateUser(v.id, v.p), onSuccess: refresh, onError })
  const remove = useMutation({ mutationFn: (id: number) => api.deleteUser(id), onSuccess: () => { refresh(); setDeleting(null) }, onError })

  if (!session.user.admin) return <div className="p-10 text-sm text-muted-foreground">Administrators only.</div>
  return (
    <div className="mx-auto grid max-w-4xl gap-8 px-8 py-10">
      <h1 className="text-2xl font-semibold tracking-tight">Accounts</h1>
      {error && <Alert variant="destructive"><AlertDescription>{(error as Error).message}</AlertDescription></Alert>}
      <div className="divide-y rounded-md border">
        {users.map((u) => (
          <div key={u.id} className="flex items-center gap-3 px-3 py-2 text-sm">
            <div className="min-w-0 flex-1">
              <div className="truncate font-medium">{u.displayName} {u.id === session.user.id && <span className="text-muted-foreground">(you)</span>}</div>
              <div className="font-mono text-xs text-muted-foreground">{u.username} · created {ago(u.createdAt)}</div>
            </div>
            {u.disabled && <Badge variant="destructive">disabled</Badge>}
            <Field orientation="horizontal" className="w-auto gap-1.5" data-disabled={u.id === session.user.id}>
              <Checkbox id={`user-${u.id}-admin`} checked={u.admin} disabled={u.id === session.user.id} onCheckedChange={(v) => update.mutate({ id: u.id, p: { admin: v === true } })} />
              <FieldLabel htmlFor={`user-${u.id}-admin`} className="text-xs font-normal">admin</FieldLabel>
            </Field>
            <Button variant="ghost" size="xs" disabled={u.id === session.user.id} onClick={() => update.mutate({ id: u.id, p: { disabled: !u.disabled } })}>
              {u.disabled ? 'Enable' : 'Disable'}
            </Button>
            <Button variant="ghost" size="xs" onClick={() => setResetting(u)}>Set password</Button>
            <Button variant="ghost" size="icon-sm" disabled={u.id === session.user.id} onClick={() => setDeleting(u)} aria-label={`Delete ${u.username}`}><Trash2Icon /></Button>
          </div>
        ))}
      </div>
      <Card className="gap-3 py-4 shadow-none">
        <CardHeader className="px-4">
          <CardTitle><h2>New account</h2></CardTitle>
        </CardHeader>
        <CardContent className="grid gap-3 px-4">
          <div className="grid grid-cols-3 gap-3">
            <Field className="gap-1.5">
              <FieldLabel htmlFor="new-username">Username</FieldLabel>
              <Input id="new-username" value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} className="font-mono" autoComplete="off" />
            </Field>
            <Field className="gap-1.5">
              <FieldLabel htmlFor="new-display-name">Display name</FieldLabel>
              <Input id="new-display-name" value={form.displayName} onChange={(e) => setForm({ ...form, displayName: e.target.value })} />
            </Field>
            <Field className="gap-1.5">
              <FieldLabel htmlFor="new-password">Initial password</FieldLabel>
              <Input id="new-password" type="password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} autoComplete="new-password" />
            </Field>
          </div>
          <div className="flex items-center gap-4">
            <Field orientation="horizontal" className="w-auto gap-2">
              <Checkbox id="new-admin" checked={form.admin} onCheckedChange={(v) => setForm({ ...form, admin: v === true })} />
              <FieldLabel htmlFor="new-admin" className="font-normal">Administrator</FieldLabel>
            </Field>
            <Button className="ml-auto" onClick={() => create.mutate()} disabled={!form.username.trim() || form.password.length < 10 || create.isPending}><UserPlusIcon /> Create</Button>
          </div>
        </CardContent>
        <CardFooter className="px-4">
          <CardDescription className="text-xs">Share the initial password privately; the user can change it under their account menu.</CardDescription>
        </CardFooter>
      </Card>
      {resetting && <SetPassword user={resetting} onClose={() => setResetting(null)} onSave={(password) => update.mutate({ id: resetting.id, p: { password } }, { onSuccess: () => { setResetting(null); toast.success('Password set; their sessions ended') } })} />}
      <AlertDialog open={!!deleting} onOpenChange={(o) => !o && setDeleting(null)}>
        <AlertDialogContent className="data-[size=default]:sm:max-w-sm">
          <AlertDialogHeader>
            <AlertDialogTitle>Delete {deleting?.username}?</AlertDialogTitle>
            <AlertDialogDescription>They lose access to every workspace. Their notebooks and data stay in the workspaces.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel variant="ghost">Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={remove.isPending}
              onClick={(e) => {
                e.preventDefault()
                if (deleting) remove.mutate(deleting.id)
              }}
            >
              {remove.isPending && <Spinner />} Delete account
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

function SetPassword({ user, onClose, onSave }: { user: AdminUser; onClose: () => void; onSave: (p: string) => void }) {
  const [pw, setPw] = useState('')
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-sm">
        <DialogHeader>
          <DialogTitle>New password for {user.username}</DialogTitle>
          <DialogDescription>Their current sessions end.</DialogDescription>
        </DialogHeader>
        <Input type="password" autoComplete="new-password" value={pw} onChange={(e) => setPw(e.target.value)} placeholder="10+ characters" aria-label="New password" />
        <DialogFooter>
          <DialogClose asChild><Button variant="ghost">Cancel</Button></DialogClose>
          <Button onClick={() => onSave(pw)} disabled={pw.length < 10}>Set password</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
